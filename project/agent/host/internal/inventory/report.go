// Package inventory collects allowlisted on-disk and process metadata without activating services.
package inventory

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/nginx"
)

type fields = map[string]any
type report struct {
	c      hostconfig.Settings
	values fields
	issues []map[string]string
}

func (r *report) issue(section, reason string) {
	r.issues = append(r.issues, map[string]string{"section": section, "reason": reason})
}
func (r *report) result(section string, v any, err error) any {
	if err == nil {
		return v
	}
	reason := "Unavailable"
	if os.IsNotExist(err) {
		reason = "FileNotFoundError"
	} else if os.IsPermission(err) {
		reason = "PermissionError"
	}
	r.issue(section, reason)
	return nil
}
func stringValue(c hostconfig.Settings, k string) any {
	if v, ok := c[k]; ok {
		return v
	}
	return nil
}

var slug = regexp.MustCompile("^[a-z][a-z0-9-]{1,47}$")

func Collect(source, state, project string, out io.Writer) error {
	var raw fields
	origin := "project_only"
	if project == "" {
		if err := hostconfig.Read(filepath.Join(source, "deployment.json"), &raw); err != nil {
			return errors.New("inventory requires deployment metadata")
		}
		project, _ = raw["project"].(string)
		origin = "bundle_only"
	}
	if !slug.MatchString(project) {
		return errors.New("invalid inventory project slug")
	}
	if state == "" {
		state = filepath.Join("/var/lib/observability-setup", project)
	}
	r := report{hostconfig.Settings{}, fields{}, []map[string]string{}}
	for k, v := range raw {
		if s, ok := v.(string); ok {
			r.c[k] = s
		}
	}
	var saved fields
	if err := hostconfig.Read(filepath.Join(state, "settings.json"), &saved); err != nil {
		r.result("saved_settings", nil, err)
	} else {
		if saved == nil || saved["project"] != project {
			return errors.New("inventory saved settings belong to another project")
		}
		for k, v := range saved {
			if s, ok := v.(string); ok {
				r.c[k] = s
			} else if v != nil {
				delete(r.c, k)
				r.issue(k, "InvalidSavedValue")
			}
		}
		origin = "saved_settings"
	}
	c := r.c
	configured := fields{}
	for _, k := range strings.Fields("magento_root user php_bin fpm_bin fpm_service fpm_pool fpm_config fpm_pool_dir nginx_bin nginx_main nginx_vhost consumers supervisor_config") {
		if v, ok := c[k]; ok {
			configured[k] = v
		}
	}
	for _, k := range strings.Fields("magento_root user php_bin fpm_bin fpm_service fpm_pool fpm_config nginx_bin nginx_main") {
		if c[k] == "" {
			r.issue(k, "NotConfigured")
		}
	}
	flags := fields{}
	for _, k := range strings.Fields("tracing_provider fpm_mode prepared finished php_runtime_ready runtime_applied signals_verified cron cron_metrics") {
		allowed := "yes no"
		switch k {
		case "tracing_provider":
			allowed = "otel none"
		case "fpm_mode":
			allowed = "existing isolated"
		}
		flags[k] = nil
		if v, ok := c[k]; ok {
			if slices.Contains(strings.Fields(allowed), v) {
				flags[k] = v
			} else {
				r.issue(k, "InvalidSavedValue")
			}
		}
	}
	r.values = fields{"format": 1, "purpose": "migration_inventory", "read_only": true, "project": project, "captured_at": time.Now().UTC().Format(time.RFC3339), "settings_source": origin, "configured": configured, "runtime_verified": false, "saved_runtime_state": flags, "magento_root": nil}
	if p := c["magento_root"]; p != "" {
		v, e := pathRecord(p)
		r.values["magento_root"] = r.result("magento_root", v, e)
	}
	r.packages()
	r.php()
	r.services()
	r.logs()
	if c["fpm_bin"] != "" && c["fpm_config"] != "" {
		v, e := r.pools()
		r.values["fpm_pools_on_disk"] = r.result("fpm_pools", v, e)
	}
	if c["nginx_bin"] != "" && c["nginx_main"] != "" {
		path, e := filepath.EvalSymlinks(c["nginx_main"])
		var v any
		if e == nil {
			var b []byte
			b, e = readRegular(path, 16<<20)
			if e == nil {
				var includes bool
				v, includes, e = nginx.Inventory(path, string(b))
				if includes {
					r.issue("nginx_config_includes", "NotInspected")
				}
			}
		}
		r.values["nginx_on_disk"] = r.result("nginx", v, e)
	}
	if c["cron"] == "no" {
		r.values["cron"] = fields{"inspected": false, "reason": "DisabledInSettings"}
	} else if c["user"] != "" {
		v, e := r.cron()
		r.values["cron"] = r.result("cron", v, e)
	}
	if p := c["supervisor_config"]; p != "" {
		v, e := pathRecord(p)
		r.values["supervisor_configuration"] = r.result("supervisor", v, e)
	}
	r.values["issues"] = r.issues
	r.values["status"] = "collected_requires_review"
	if len(r.issues) > 0 {
		r.values["status"] = "partial"
	}
	r.values["requires_operator_review"] = []string{"Match the selected FPM service, pool and Nginx route to the storefront.", "Verify worker ini and extensions with the runtime probe before cutover.", "Confirm which installed Redis and queue clients the application uses.", "Review cron and consumer commands privately.", "EnvironmentFile contents, ExecStart arguments and Magento env.php are omitted.", "Verify routing separately from saved flags, isolation receipts and master mappings.", "Verify log receiver selection, service access and delivery to storage.", "Review rollout suitability and workload overhead separately."}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(r.values)
}
func Run(args []string, out io.Writer) error {
	switch {
	case len(args) == 2 && args[0] == "--project":
		return Collect("", "", args[1], out)
	case len(args) == 0:
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return Collect(filepath.Dir(exe), "", "", out)
	}
	return fmt.Errorf("usage: observability-agent inventory [--project SLUG]")
}

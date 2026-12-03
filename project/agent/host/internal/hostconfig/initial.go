package hostconfig

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var Slug = regexp.MustCompile("^[a-z][a-z0-9-]{1,47}$")

func Initial(dir string) (Settings, error) {
	var d map[string]any
	if err := Read(filepath.Join(dir, "deployment.json"), &d); err != nil {
		return nil, err
	}
	stringValue := func(k, def string) string {
		if v := d[k]; v != nil && v != "" {
			return fmt.Sprint(v)
		}
		return def
	}
	switch stringValue("bundle_format", "agent-only-v1") {
	case "agent-only-v1", "agent-only-v2", "agent-only-v3":
	default:
		return nil, errors.New("unsupported project bundle format")
	}
	project := stringValue("project", "")
	if !Slug.MatchString(project) || d["runtime"] != "native" {
		return nil, errors.New("native bundle with a valid project slug required")
	}
	raw, ok := d["features"].([]any)
	if !ok {
		return nil, errors.New("missing bundle features")
	}
	features := []string{}
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			return nil, errors.New("invalid bundle feature")
		}
		features = append(features, s)
	}
	provider := "none"
	if slices.Contains(features, "otel") || slices.Contains(features, "traces") {
		provider = "otel"
	}
	provider = stringValue("tracing_provider", provider)
	if provider != "otel" && provider != "none" {
		return nil, errors.New("only OpenTelemetry tracing or disabled tracing is supported")
	}
	var cfg struct {
		Receivers struct {
			Log   struct{ Include []string } `json:"filelog/magento"`
			Nginx *struct{ Endpoint string } `json:"nginx"`
		}
	}
	if err := Read(filepath.Join(dir, "collector.yaml"), &cfg); err != nil {
		return nil, err
	}
	mage := "/srv/shop/current"
	if len(cfg.Receivers.Log.Include) > 0 {
		mage, _, _ = strings.Cut(cfg.Receivers.Log.Include[0], "/var/log/")
	}
	mage = stringValue("magento_root", mage)
	c := Settings{"project": project, "features": strings.Join(features, ","), "tracing_provider": provider, "magento_root": mage, "state_root": stringValue("state_root", "/var/lib/observability-"+project), "bin_dir": stringValue("bin_dir", "/usr/local/bin"), "log_root": stringValue("log_root", mage+"/var/log"), "endpoint": stringValue("central_endpoint", ""), "trace_sample_rate": stringValue("trace_sample_rate", "0.1")}
	for _, k := range strings.Fields("agent_root node php_version server_module hostname") {
		c[k] = stringValue(k, "")
	}
	for _, k := range strings.Fields("python_bin agent_user agent_group collector_port metrics_port vmagent_port health_port rum_port profiles_port zipkin_port") {
		if d[k] != nil {
			c[k] = stringValue(k, "")
		}
	}
	if cfg.Receivers.Nginx != nil && c.Has("infrastructure") {
		c["metric_services"] = "node nginx"
		c["nginx_status_url"] = cfg.Receivers.Nginx.Endpoint
	}
	if c["agent_root"] == "" || c["node"] == "" || c["endpoint"] == "" {
		return nil, errors.New("bundle lacks an agent path, node or central endpoint")
	}
	return c, nil
}
func Provider(c Settings) string {
	if v := c["tracing_provider"]; v != "" {
		return v
	}
	if c["server_module"] != "" {
		return "otel"
	}
	return "none"
}

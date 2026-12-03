package fpm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

type effectivePools = map[string]map[string]string

var globalSettings = strings.Fields("emergency_restart_interval emergency_restart_threshold process_control_timeout process.max process.priority rlimit_files rlimit_core events.mechanism log_limit log_buffering")

func Effective(c hostconfig.Settings, path, ini, scan string, env []string) (effectivePools, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args := []string{"-F", "-O", "-tt", "-y", path}
	if ini != "" {
		args = append(args, "-c", ini)
	}
	cmd := exec.CommandContext(ctx, c["fpm_bin"], args...)
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = append(env, "OTEL_PHP_AUTOLOAD_ENABLED=false")
	if scan != "" {
		cmd.Env = append(cmd.Env, "PHP_INI_SCAN_DIR="+scan)
	}
	b, err := cmd.CombinedOutput()
	if err != nil {
		root, _ := hostconfig.Resolve(filepath.Join(c["agent_root"], "php-runtime"))
		config, _ := hostconfig.Resolve(path)
		if ini != "" && within(config, root) {
			log := filepath.Join(filepath.Dir(path), "check-failure.log")
			if e := hostconfig.Write(log, b, 0600); e != nil {
				return nil, e
			}
			return nil, fmt.Errorf("private FPM configuration check failed; diagnostic: %s", log)
		}
		return nil, errors.New("FPM configuration check failed; inspect its local error log")
	}
	notice := regexp.MustCompile(`^\[[^\n]+\] NOTICE: `)
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) != "" && !notice.MatchString(line) {
			return nil, errors.New("unexpected FPM configuration output")
		}
	}
	pools := Pools(string(b), true)
	if pools["global"] == nil || pools[c["fpm_pool"]] == nil {
		return nil, errors.New("selected FPM pool is missing")
	}
	return pools, nil
}
func IsolationSource(c hostconfig.Settings, pools effectivePools) (map[string]string, error) {
	pool := pools[c["fpm_pool"]]
	if pool["listen"] == "" || pool["listen"] == "undefined" {
		return nil, errors.New("missing source FPM listener")
	}
	globals := map[string]any{}
	for _, k := range globalSettings {
		globals[k] = nil
		if v, ok := pools["global"][k]; ok {
			globals[k] = v
		}
	}
	sha, err := hostconfig.LegacyDigest(map[string]any{"pool": pool, "globals": globals})
	if err != nil {
		return nil, err
	}
	binary, err := hostconfig.Resolve(c["fpm_bin"])
	if err != nil {
		return nil, err
	}
	path, err := hostconfig.Resolve(c["fpm_config"])
	if err != nil {
		return nil, err
	}
	return map[string]string{"binary": binary, "config": path, "pool": c["fpm_pool"], "sha256": sha}, nil
}
func iniValue(v string) (string, error) {
	for _, r := range v {
		if r < 32 || r == 127 {
			return "", errors.New("control character in FPM directive")
		}
	}
	return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "$", "\\$").Replace(v) + "\"", nil
}
func renderCandidate(pool, globals map[string]string, name string) (string, error) {
	var b strings.Builder
	b.WriteString("; Prepared pool copy; source service is unchanged\n[global]\ndaemonize = no\nerror_log = /dev/null\nlog_level = notice\n")
	directive := regexp.MustCompile(`^[A-Za-z0-9_.]+(?:\[[A-Za-z0-9_.-]+\])?$`)
	put := func(k, v string) error {
		if !directive.MatchString(k) {
			return errors.New("invalid FPM directive name")
		}
		if v == "undefined" {
			return nil
		}
		quoted, err := iniValue(v)
		if err == nil {
			fmt.Fprintf(&b, "%s = %s\n", k, quoted)
		}
		return err
	}
	for _, k := range globalSettings {
		if v := globals[k]; v != "" {
			if err := put(k, v); err != nil {
				return "", err
			}
		}
	}
	if !poolSection.MatchString("[" + name + "]") {
		return "", errors.New("invalid FPM pool name")
	}
	fmt.Fprintf(&b, "[%s]\n", name)
	keys := make([]string, 0, len(pool))
	for k := range pool {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "request_slowlog_trace_depth" && (pool["slowlog"] == "" || pool["slowlog"] == "undefined") {
			continue
		}
		if err := put(k, pool[k]); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

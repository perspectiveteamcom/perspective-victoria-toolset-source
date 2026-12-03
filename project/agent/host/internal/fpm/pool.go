package fpm

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

func fragment(c hostconfig.Settings, agent string) (string, error) {
	text := "; Managed by observability setup: " + c["project"] + "\n[" + c["fpm_pool"] + "]\n"
	if agent != "" {
		env, err := hostconfig.EnvironmentFile(filepath.Join(agent, "php.env"))
		if err != nil {
			return "", err
		}
		for _, k := range env.Keys {
			text += "env[" + k + "] = " + hostconfig.Quoted(env.Values[k]) + "\n"
		}
	}
	if c["metric_fpm"] == "yes" {
		text += "pm.status_path = /fpm-status\npm.status_listen = " + c["fpm_status_address"] + "\n"
	}
	return text, nil
}
func removeEnvironment(text, pool string, keys map[string]bool) string {
	var out strings.Builder
	var section string
	header := regexp.MustCompile(`^\s*\[([^]\r\n]+)\]\s*(?:[;#].*)?$`)
	setting := regexp.MustCompile(`^\s*env\[([A-Za-z_][A-Za-z0-9_]*)\]\s*=`)
	for _, line := range strings.SplitAfter(text, "\n") {
		if m := header.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			section = m[1]
		}
		if m := setting.FindStringSubmatch(line); m != nil && section == pool && keys[m[1]] {
			continue
		}
		out.WriteString(line)
	}
	return out.String()
}
func refresh(c hostconfig.Settings, template, dir string) error {
	agent := c["agent_root"]
	var collector, desired map[string]any
	if err := hostconfig.Read(filepath.Join(agent, "collector.yaml"), &collector); err != nil {
		return err
	}
	if err := hostconfig.Read(template, &desired); err != nil {
		return err
	}
	proc, _ := collector["processors"].(map[string]any)
	target, _ := desired["processors"].(map[string]any)
	if proc == nil || target["transform/privacy"] == nil {
		return errors.New("missing Collector privacy processor")
	}
	proc["transform/privacy"] = target["transform/privacy"]
	if err := hostconfig.JSON(filepath.Join(dir, "collector.yaml"), collector); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Join(dir, "collector.yaml"), 0640); err != nil {
		return err
	}
	env, err := hostconfig.EnvironmentFile(filepath.Join(agent, "php.env"))
	if err != nil {
		return err
	}
	var disabled []string
	for _, name := range strings.Split(env.Values["OTEL_PHP_DISABLED_INSTRUMENTATIONS"], ",") {
		if n := strings.TrimSpace(name); n != "" {
			disabled = append(disabled, n)
		}
	}
	if !slices.Contains(disabled, "pdo") {
		disabled = append(disabled, "pdo")
	}
	env.Set("OTEL_PHP_DISABLED_INSTRUMENTATIONS", strings.Join(disabled, ","))
	if err = hostconfig.Write(filepath.Join(dir, "php.env"), []byte(env.String()), 0644); err != nil {
		return err
	}
	f, err := fragment(c, dir)
	if err != nil {
		return err
	}
	if err = hostconfig.Write(filepath.Join(dir, "fpm.conf"), []byte(f), 0644); err != nil {
		return err
	}
	b, err := os.ReadFile(c["fpm_config"])
	if err != nil {
		return err
	}
	upd := removeEnvironment(string(b), c["fpm_pool"], map[string]bool{"OTEL_PHP_DISABLED_INSTRUMENTATIONS": true})
	if upd != string(b) {
		return hostconfig.Write(filepath.Join(dir, "fpm-main.conf"), []byte(upd), 0644)
	}
	return nil
}
func override(c hostconfig.Settings, dump, target string) (string, error) {
	names := ApplicationPools(dump)
	if len(names) != 1 || names[0] != c["fpm_pool"] {
		return "", errors.New("OpenTelemetry needs a dedicated FPM service for this shop")
	}
	start, err := property(c["fpm_service"], "ExecStart")
	if err != nil {
		return "", err
	}
	if err = ServiceCheck(c, c["fpm_config"], start, c["runtime_applied"] == "yes"); err != nil {
		return "", err
	}
	base := filepath.Join(c["agent_root"], "php-runtime/otel/sapi/fpm")
	ini, scan := filepath.Join(base, "php.ini"), filepath.Join(base, "conf.d")
	fi, err := os.Stat(ini)
	if err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("prepare the private OpenTelemetry PHP runtime first")
	}
	fi, err = os.Stat(scan)
	if err != nil || !fi.IsDir() {
		return "", errors.New("missing private PHP scan directory")
	}
	scanVar := "PHP_INI_SCAN_DIR=" + scan
	args := []string{"/usr/bin/env", scanVar, c["fpm_bin"], "-F", "-O", "-y", target, "-c", ini}
	excimer := filepath.Join(c["agent_root"], "php-runtime/excimer/excimer.so")
	if fi, err = os.Stat(excimer); err == nil && fi.Mode().IsRegular() && c.Has("profiles") {
		args = append(args, "-d", "extension="+excimer)
	}
	for i, s := range args {
		args[i] = hostconfig.Quoted(s)
	}
	return "[Service]\nEnvironment=" + hostconfig.Quoted(scanVar) + "\nExecStart=\nExecStart=" + strings.Join(args, " ") + "\n", nil
}
func isolated(c hostconfig.Settings, conf, unit string) (map[string]string, error) {
	active, err := Inspect(c, nil)
	if err != nil {
		return nil, err
	}
	if active == nil || !active.Running {
		return nil, errors.New("active isolated FPM service is not running")
	}
	c["fpm_service"], c["fpm_config"], c["runtime_applied"] = active.Service, active.Config, "yes"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dump, err := exec.CommandContext(ctx, c["fpm_bin"], "-F", "-O", "-tt", "-y", active.Config).CombinedOutput()
	if err != nil {
		return nil, errors.New("active isolated FPM configuration could not be loaded")
	}
	root := filepath.Join(c["agent_root"], "php-runtime/otel/isolated-fpm")
	dest, pooldir := filepath.Join(root, "php-fpm.conf"), filepath.Join(root, "pool.d")
	env, err := hostconfig.EnvironmentFile(filepath.Join(c["agent_root"], "php.env"))
	if err != nil {
		return nil, err
	}
	remove := map[string]bool{"PHPRC": true, "PHP_INI_SCAN_DIR": true}
	for _, k := range env.Keys {
		remove[k] = true
	}
	raw, err := os.ReadFile(active.Config)
	if err != nil {
		return nil, err
	}
	fixed := removeEnvironment(string(raw), c["fpm_pool"], remove) + "\ninclude = " + filepath.Join(pooldir, "*.conf") + "\n"
	body, err := override(c, string(dump), dest)
	if err != nil {
		return nil, err
	}
	if err = hostconfig.Write(conf, []byte(fixed), 0644); err != nil {
		return nil, err
	}
	if err = hostconfig.Write(unit, []byte(body), 0644); err != nil {
		return nil, err
	}
	return map[string]string{"service": active.Service, "config": dest, "pool_dir": pooldir}, nil
}

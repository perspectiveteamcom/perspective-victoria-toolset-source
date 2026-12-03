package inventory

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/hostconfig"
)

func exitCode(err error) int {
	var e *exec.ExitError
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return -1
}

type limited struct{ b bytes.Buffer }

func (l *limited) Write(b []byte) (int, error) {
	if l.b.Len()+len(b) > 16<<20 {
		return 0, errors.New("inventory probe exceeded output limit")
	}
	return l.b.Write(b)
}
func command(program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = append(os.Environ(), "OTEL_PHP_AUTOLOAD_ENABLED=false", "OTEL_SDK_DISABLED=true", "OBSERVABILITY_COMPAT_ENABLED=false")
	var b limited
	cmd.Stdout = &b
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return b.b.String(), nil
}
func (r *report) php() {
	result := fields{}
	r.values["php"] = result
	for _, s := range [][3]string{{"cli", "php_bin", "cli_ini_dir"}, {"fpm_probe", "fpm_bin", "fpm_ini_dir"}} {
		if r.c[s[1]] == "" {
			r.issue(s[0], "BinaryNotConfigured")
			continue
		}
		v, e := r.phpInfo(s[1], s[2])
		result[s[0]] = r.result(s[0], v, e)
	}
}
func (r *report) phpInfo(bin, dir string) (fields, error) {
	path := r.c[bin]
	text, err := command(path, "-n", "-i")
	if err != nil {
		return nil, err
	}
	allowed := []string{"PHP Version", "PHP API", "Zend Extension Build", "Thread Safety", "Debug Build", "Configuration File (php.ini) Path", "extension_dir"}
	values := map[string]string{}
	for _, l := range strings.Split(text, "\n") {
		key, v, ok := strings.Cut(l, " => ")
		if ok && slices.Contains(allowed, key) {
			v, _, _ = strings.Cut(v, " => ")
			if _, seen := values[key]; !seen {
				values[key] = v
			}
		}
	}
	for _, k := range []string{"PHP Version", "PHP API", "Thread Safety"} {
		if values[k] == "" {
			return nil, errors.New("incomplete PHP build")
		}
	}
	binary, err := pathRecord(path)
	if err != nil {
		return nil, err
	}
	rows := []fields{}
	if r.c[dir] != "" {
		files, err := filepath.Glob(filepath.Join(r.c[dir], "*.ini"))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			v, err := pathRecord(f)
			if err != nil {
				return nil, err
			}
			rows = append(rows, v)
		}
	}
	return fields{"binary": binary, "build_without_ini": values, "configured_scan_directory": stringValue(r.c, dir), "configured_ini_files": rows}, nil
}

var serviceName = regexp.MustCompile(`^[A-Za-z0-9_.@-]+\.service$`)
var modules = regexp.MustCompile(`/[^\s]*(?:opentelemetry|excimer|redis|pdo_mysql)\.so(?: \(deleted\))?`)

func process(pid int) (fields, error) {
	root := filepath.Join("/proc", strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(root, "stat"))
	if err != nil {
		return nil, err
	}
	idx := strings.LastIndex(string(stat), ")")
	if idx < 0 {
		return nil, errors.New("incomplete process identity")
	}
	parts := strings.Fields(string(stat)[idx+1:])
	if len(parts) < 20 {
		return nil, errors.New("incomplete process statistics")
	}
	m, err := readRegular(filepath.Join(root, "maps"), 16<<20)
	if err != nil {
		return nil, err
	}
	exe, err := filepath.EvalSymlinks(filepath.Join(root, "exe"))
	if err != nil {
		return nil, err
	}
	paths := modules.FindAllString(string(m), -1)
	slices.Sort(paths)
	if paths == nil {
		paths = []string{}
	}
	return fields{"pid": pid, "start_ticks": parts[19], "executable": exe, "loaded_extension_paths": slices.Compact(paths)}, nil
}
func (r *report) service(name string) (fields, error) {
	if !serviceName.MatchString(name) {
		return nil, errors.New("invalid service name")
	}
	keys := strings.Fields("MainPID LoadState ActiveState SubState FragmentPath DropInPaths User Group Type EnvironmentFiles Requires Wants After MemoryMax CPUQuotaPerSecUSec PrivateTmp ProtectSystem")
	text, err := command("systemctl", "show", name, "--property="+strings.Join(keys, ","))
	if err != nil {
		return nil, err
	}
	out := fields{}
	for _, l := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(l, "=")
		if ok && slices.Contains(keys, k) {
			out[k] = v
		}
	}
	p, _ := out["MainPID"].(string)
	pid, err := strconv.Atoi(p)
	if err != nil || pid < 0 || out["LoadState"] != "loaded" {
		return nil, errors.New("incomplete service information")
	}
	if pid > 0 {
		v, e := process(pid)
		out["process"] = r.result("process_"+name, v, e)
	}
	return out, nil
}
func (r *report) isolated() (fields, error) {
	c := r.c
	path := filepath.Join(c["agent_root"], "active-isolated-fpm.json")
	var a fpm.Active
	err := hostconfig.Read(path, &a)
	if os.IsNotExist(err) && c["runtime_applied"] != "yes" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if a.Files[a.Config] == "" || !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+.][A-Za-z0-9.-]+)?$`).MatchString(a.Version) {
		return nil, errors.New("incomplete receipt")
	}
	if !regexp.MustCompile(`^127\.0\.0\.1:[0-9]+$`).MatchString(a.Listener) {
		return nil, errors.New("invalid private listener")
	}
	_, port, _ := strings.Cut(a.Listener, ":")
	n, err := strconv.Atoi(port)
	if err != nil || n < 1024 || n > 65535 {
		return nil, errors.New("invalid private listener")
	}
	if _, err = fpm.Inspect(c, &a); err != nil {
		return nil, err
	}
	receipt, err := pathRecord(path)
	if err != nil {
		return nil, err
	}
	config, err := pathRecord(a.Config)
	if err != nil {
		return nil, err
	}
	return fields{"receipt": receipt, "receipt_validated": true, "service": a.Service, "config": config, "listener": a.Listener, "tracer_version": a.Version, "service_running": a.Running, "storefront_routing_verified": false}, nil
}
func (r *report) services() {
	c := r.c
	var isolated any
	r.values["isolated_fpm"] = nil
	names := []string{c["fpm_service"]}
	if c["fpm_mode"] == "isolated" {
		v, e := r.isolated()
		r.values["isolated_fpm"] = r.result("isolated_fpm", v, e)
		if e == nil && v != nil {
			isolated = v["service"]
			names = append(names, isolated.(string))
		}
	}
	r.values["fpm_service_roles"] = fields{"source": stringValue(c, "fpm_service"), "isolated_receipt": isolated}
	names = append(names, strings.Fields(c["consumers"])...)
	units := fields{}
	for _, n := range names {
		if n == "" {
			continue
		}
		if _, seen := units[n]; seen {
			continue
		}
		v, e := r.service(n)
		units[n] = r.result("service_"+n, v, e)
	}
	r.values["services"] = units
}

var cronJob = regexp.MustCompile(`\b(cron:run|queue:consumers:start)\b`)

func (r *report) cron() (fields, error) {
	text, err := command("crontab", "-u", r.c["user"], "-l")
	if err != nil {
		return nil, err
	}
	jobs := []fields{}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || (!strings.Contains(line, "bin/magento") && !strings.Contains(line, "magento-")) {
			continue
		}
		m := cronJob.FindString(line)
		if m != "" {
			jobs = append(jobs, fields{"magento_command": m, "line_sha256": digest([]byte(line))})
		}
	}
	return fields{"inspected": true, "magento_jobs": jobs, "other_commands_omitted": true}, nil
}

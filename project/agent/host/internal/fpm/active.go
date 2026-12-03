package fpm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

type Active struct {
	Fingerprint string            `json:"runtime_fingerprint"`
	Service     string            `json:"service"`
	Config      string            `json:"config"`
	UnitSHA     string            `json:"unit_sha256"`
	Files       map[string]string `json:"files"`
	Listeners   []string          `json:"listeners"`
	Listener    string            `json:"listener"`
	Version     string            `json:"version"`
	PHPVersion  string            `json:"php_version"`
	Features    string            `json:"features"`
	Running     bool              `json:"running"`
}

func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}
func same(a, b string) bool {
	x, err := hostconfig.Resolve(a)
	if err != nil {
		return false
	}
	y, err := hostconfig.Resolve(b)
	return err == nil && x == y
}
func ServiceCheck(c hostconfig.Settings, config, command string, applied bool) error {
	path := regexp.MustCompile(`\bpath=([^;]+?)\s*;`).FindStringSubmatch(command)
	argv := regexp.MustCompile(`argv\[\]=(.*?)\s*;\s*ignore_errors=`).FindStringSubmatch(command)
	if path == nil || argv == nil {
		return errors.New("FPM service does not launch selected binary")
	}
	words, err := hostconfig.Words(argv[1])
	if err != nil || len(words) == 0 {
		return errors.New("unexpected FPM ExecStart")
	}
	foreground := slices.Contains(words, "-F") || slices.Contains(words, "--nodaemonize")
	if same(path[1], "/usr/bin/env") && c["tracing_provider"] == "otel" && applied {
		expected := "PHP_INI_SCAN_DIR=" + filepath.Join(c["agent_root"], "php-runtime/otel/sapi/fpm/conf.d")
		if len(words) < 3 || !same(words[0], path[1]) || words[1] != expected {
			return errors.New("unexpected FPM environment wrapper")
		}
		words = words[2:]
	} else if !same(path[1], c["fpm_bin"]) {
		return errors.New("FPM service does not launch the selected binary")
	}
	if !same(words[0], c["fpm_bin"]) {
		return errors.New("unexpected FPM ExecStart")
	}
	for i := 1; i < len(words); i++ {
		arg := words[i]
		switch {
		case slices.Contains([]string{"--nodaemonize", "-F", "--force-stderr", "-O"}, arg):
			continue
		case (arg == "--fpm-config" || arg == "-y") && i+1 < len(words):
			i++
			if !same(words[i], config) {
				return errors.New("service uses a different FPM pool configuration")
			}
		case strings.HasPrefix(arg, "--fpm-config="):
			if !same(strings.TrimPrefix(arg, "--fpm-config="), config) {
				return errors.New("service uses a different FPM pool configuration")
			}
		case arg == "-d" && applied && i+1 < len(words) && words[i+1] == "extension="+filepath.Join(c["agent_root"], "php-runtime/excimer/excimer.so"):
			i++
		case arg == "-c" && applied && i+1 < len(words):
			i++
			ini, err := hostconfig.Resolve(words[i])
			base, e := hostconfig.Resolve(filepath.Join(c["agent_root"], "php-runtime"))
			if err != nil || e != nil || !within(ini, base) {
				return errors.New("unmanaged FPM php.ini override")
			}
		default:
			return errors.New("custom FPM ExecStart arguments require an explicit deployment plan")
		}
	}
	if !foreground {
		return errors.New("activation requires a foreground FPM service")
	}
	return nil
}
func property(unit, name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "systemctl", "show", "--property="+name, "--value", unit).Output()
	return strings.TrimSpace(string(b)), err
}
func Inspect(c hostconfig.Settings, r *Active) (*Active, error) {
	if r == nil {
		r = &Active{}
		err := hostconfig.Read(filepath.Join(c["agent_root"], "active-isolated-fpm.json"), r)
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	if !regexp.MustCompile("^" + regexp.QuoteMeta("observability-"+c["project"]+"-php") + `(?:-g[0-9a-f]{12})?\.service$`).MatchString(r.Service) {
		return nil, errors.New("managed isolated FPM service ownership changed")
	}
	unit := filepath.Join("/etc/systemd/system", r.Service)
	st, err := os.Lstat(unit)
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("managed isolated FPM unit changed")
	}
	b, err := os.ReadFile(unit)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != r.UnitSHA {
		return nil, errors.New("managed isolated FPM unit changed outside setup")
	}
	root, err := hostconfig.Resolve(filepath.Join(c["agent_root"], "php-runtime"))
	if err != nil {
		return nil, err
	}
	for path, expected := range r.Files {
		physical, err := filepath.EvalSymlinks(path)
		if err != nil || !within(physical, root) {
			return nil, errors.New("isolated FPM configuration path changed")
		}
		b, err := os.ReadFile(physical)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != expected {
			return nil, errors.New("active isolated FPM configuration changed outside setup")
		}
	}
	fragment, err := property(r.Service, "FragmentPath")
	if err != nil || fragment != unit {
		return nil, errors.New("isolated FPM fragment changed")
	}
	drops, err := property(r.Service, "DropInPaths")
	if err != nil || drops != "" {
		return nil, errors.New("isolated FPM unit has unexpected overrides")
	}
	start, err := property(r.Service, "ExecStart")
	if err != nil {
		return nil, err
	}
	if err = ServiceCheck(c, r.Config, start, true); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", r.Service).Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || ctx.Err() != nil) {
		return nil, err
	}
	r.Running = err == nil
	return r, nil
}

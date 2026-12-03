package wizard

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/hostconfig"
)

func sharedGroup(worker, cli string) (string, error) {
	a, err := user.Lookup(worker)
	if err != nil {
		return "", err
	}
	b, err := user.Lookup(cli)
	if err != nil {
		return "", err
	}
	ga, err := a.GroupIds()
	if err != nil {
		return "", err
	}
	gb, err := b.GroupIds()
	if err != nil {
		return "", err
	}
	chosen := -1
	for _, id := range ga {
		n, err := strconv.Atoi(id)
		if err != nil {
			return "", err
		}
		if n == 0 || !slices.Contains(gb, id) {
			continue
		}
		if id == a.Gid {
			chosen = n
			break
		}
		if chosen < 0 || n < chosen {
			chosen = n
		}
	}
	if chosen < 1 {
		return "", errors.New("FPM and Magento CLI need a shared non-root group for the private PHP configuration")
	}
	group, err := user.LookupGroupId(strconv.Itoa(chosen))
	if err != nil {
		return "", err
	}
	return group.Name, nil
}
func (w *Wizard) preparePHP(t *transaction) error {
	c := w.Config
	if !w.fork() {
		return w.globalExtensions(t)
	}
	if err := w.packages("gcc", "make", "autoconf", "pkg-config"); err != nil {
		return err
	}
	pools, err := w.dumpFPM()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err = fpm.Run([]string{"fpm-user", w.settingsPath(), pools}, &buf, w.log); err != nil {
		return err
	}
	worker := strings.TrimSpace(buf.String())
	group, err := sharedGroup(worker, c["user"])
	if err != nil {
		return err
	}
	cli, err := filepath.EvalSymlinks(c["cli_ini_dir"])
	if err != nil {
		return err
	}
	fs, err := filepath.EvalSymlinks(c["fpm_ini_dir"])
	if err != nil {
		return err
	}
	root := cli
	for fs != root && !strings.HasPrefix(fs, strings.TrimSuffix(root, "/")+"/") {
		root = filepath.Dir(root)
	}
	args := []string{"--config-root", root, "--cli-scan", c["cli_ini_dir"], "--fpm-scan", c["fpm_ini_dir"], "--php", c["php_bin"], "--fpm", c["fpm_bin"], "--worker", worker, "--cli-user", c["user"], "--read-group", group}
	ini, err := w.capture(false, c["php_bin"], "-r", "echo php_ini_loaded_file() ?: \"\";")
	if err != nil {
		return err
	}
	if s := strings.TrimSpace(string(ini)); s != "" && s != "(none)" {
		args = append(args, "--cli-main", s)
	}
	info, err := w.capture(true, c["fpm_bin"], "-i")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(info), "\n") {
		if v, ok := strings.CutPrefix(line, "Loaded Configuration File => "); ok {
			if v = strings.TrimSpace(v); v != "" && v != "(none)" {
				args = append(args, "--fpm-main", v)
			}
			break
		}
	}
	runtime := filepath.Join(c["agent_root"], "php-runtime/otel")
	exe := filepath.Join(c["agent_root"], "observability-agent")
	fresh := !present(runtime)
	if !fresh {
		args = append([]string{"otel-launch-stage", "--runtime", filepath.Join(runtime, "extension"), "--sapi", filepath.Join(runtime, "sapi"), "--verify-launchers", filepath.Join(runtime, "launchers")}, args...)
	} else {
		var pin struct{ Source string }
		if err = hostconfig.Read(filepath.Join(c["agent_root"], "otel-extension.json"), &pin); err != nil {
			return err
		}
		if !regexp.MustCompile("^https://pecl[.]php[.]net/get/opentelemetry-[0-9]+[.][0-9]+[.][0-9]+[.]tgz$").MatchString(pin.Source) {
			return errors.New("invalid pinned OpenTelemetry extension URL")
		}
		archive := filepath.Join(c["agent_root"], filepath.Base(pin.Source))
		if !present(archive) {
			archive = filepath.Join(w.Work, "opentelemetry.tgz")
			if err = w.download(pin.Source, archive); err != nil {
				return err
			}
		}
		if err = t.mkdir(filepath.Dir(runtime)); err != nil {
			return err
		}
		args = append([]string{"otel-runtime-prepare", "--artifact", archive, "--destination", runtime, "--phpize", c["phpize"], "--php-config", c["php_config"]}, args...)
	}
	if err = w.run(exe, args...); err != nil {
		return err
	}
	if fresh {
		if err = t.createdRuntime(runtime); err != nil {
			return err
		}
	}
	if !w.feature("profiles") {
		return nil
	}
	cmd := w.command(c["fpm_bin"], "-c", filepath.Join(runtime, "sapi/fpm/php.ini"), "-m")
	cmd.Env = append(os.Environ(), "PHP_INI_SCAN_DIR="+filepath.Join(runtime, "sapi/fpm/conf.d"))
	buf.Reset()
	cmd.Stdout = &buf
	if cmd.Run() == nil && moduleLine(buf.String(), "excimer") {
		return nil
	}
	target := filepath.Join(c["agent_root"], "php-runtime/excimer/excimer.so")
	if present(target) && w.quiet(c["php_bin"], "-n", "-d", "extension="+target, "--ri", "excimer") == nil {
		return nil
	}
	return w.buildExcimer(t, target)
}
// Check the same private CLI and FPM configurations that Composer and finish will use.
func (w *Wizard) verifyPrivatePHP() error {
	c := w.Config
	launchers := filepath.Join(c["agent_root"], "php-runtime/otel/launchers")
	probe := `$v = phpversion("opentelemetry"); exit($v && version_compare($v, "1.4.0", ">=") && version_compare($v, "2.0.0", "<") && function_exists("OpenTelemetry\\Instrumentation\\hook") ? 0 : 1);`
	if err := w.run("runuser", "-u", c["user"], "--", filepath.Join(launchers, "run-cli"), c["php_bin"], "-r", probe); err != nil {
		return fmt.Errorf("private PHP CLI failed the OpenTelemetry version and hook check for %s: %w", c["user"], err)
	}
	var args []string
	excimer := filepath.Join(c["agent_root"], "php-runtime/excimer/excimer.so")
	if w.feature("profiles") && present(excimer) {
		args = append(args, "-d", "extension="+excimer)
	}
	modules, err := w.capture(false, filepath.Join(launchers, "run-fpm"), append(args, "-m")...)
	if err != nil {
		return err
	}
	if !moduleLine(string(modules), "opentelemetry") {
		return errors.New("private PHP-FPM failed to load OpenTelemetry")
	}
	if w.feature("profiles") && !moduleLine(string(modules), "excimer") {
		return errors.New("private PHP-FPM failed to load Excimer")
	}
	return nil
}

func moduleLine(output, name string) bool {
	return slices.Contains(strings.Split(strings.TrimSpace(output), "\n"), name)
}
func (w *Wizard) download(url, path string) error {
	return w.run("curl", "--fail", "--show-error", "--location", "--retry", "2", "--connect-timeout", "20", "--max-time", "300", url, "-o", path)
}

package wizard

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"victoria/observability-agent/internal/magento"
)

func (w *Wizard) fork() bool {
	return w.feature("otel") && w.Config["server_module"] == "ObservabilityOtel"
}
func (w *Wizard) app(capture bool, args ...string) (string, error) {
	return w.appWithInput(nil, capture, args...)
}

func (w *Wizard) appWithInput(in io.Reader, capture bool, args ...string) (string, error) {
	c := w.Config
	prefix := []string{"-u", c["user"], "--", "env", "OTEL_PHP_AUTOLOAD_ENABLED=false", "OTEL_SDK_DISABLED=true", "OBSERVABILITY_COMPAT_ENABLED=false"}
	if w.fork() {
		prefix = append(prefix, filepath.Join(c["agent_root"], "php-runtime/otel/launchers/run-cli"))
	}
	prefix = append(prefix, c["php_bin"], "bin/magento")
	cmd := w.command("runuser", append(prefix, args...)...)
	cmd.Dir = c["magento_root"]
	cmd.Stdin = in
	var b bytes.Buffer
	if capture {
		cmd.Stdout = &b
	}
	err := cmd.Run()
	return b.String(), err
}
func (w *Wizard) checkPackages(root string) error {
	c := w.Config
	return magento.Run([]string{"package-check", c["magento_root"], c["server_module"], filepath.Join(root, "otel-fork.json"), c["features"], c["cron_metrics"]}, w.output)
}
func (w *Wizard) checkMagentoFeatures() error {
	if !w.feature("rum") && !w.feature("profiles") && w.Config["cron_metrics"] != "yes" {
		return nil
	}
	if err := w.checkBaseModule(); err != nil {
		return err
	}
	if w.feature("rum") {
		value, err := w.app(true, "config:show", "observability/browser/enabled", "--no-ansi")
		if err != nil || strings.TrimSpace(value) != "1" {
			return errors.New("Frontend RUM вимкнено у Magento. Виконайте bin/magento config:set observability/browser/enabled 1 або оберіть завершення зі збіркою")
		}
	}
	return nil
}

func (w *Wizard) checkBaseModule() error {
	enabled, err := w.app(true, "module:status", "--enabled", "--no-ansi")
	if err != nil {
		return fmt.Errorf("перевірка активних Magento-модулів: %w", err)
	}
	if !slices.Contains(strings.Fields(enabled), "Perspective_Observability") {
		return errors.New("модуль Perspective_Observability не активний. Увімкніть його через deployment Magento або оберіть завершення зі збіркою")
	}
	return nil
}

func (w *Wizard) deploymentMode() error {
	s, err := w.app(true, "deploy:mode:show")
	if err != nil {
		return err
	}
	m := regexp.MustCompile(`(?m)^Current application mode: (production|developer|default)\.`).FindStringSubmatch(s)
	if m == nil {
		return errors.New("невідомий режим Magento")
	}
	w.Config["magento_mode"] = m[1]
	if m[1] == "production" && w.Config["compile"] != "yes" {
		return errors.New("production Magento requires DI/static deployment; select all required locales before setup:upgrade")
	}
	return nil
}
func (w *Wizard) deploy() error {
	c := w.Config
	status, err := w.app(true, "maintenance:status")
	if err != nil {
		return err
	}
	if !strings.Contains(status, "maintenance mode is enabled") {
		if _, err = w.app(false, "maintenance:enable"); err != nil {
			return err
		}
		c["maintenance_owned"] = "yes"
		if err = w.save(filepath.Join(w.State, "settings.json")); err != nil {
			return err
		}
	}
	modules := []string{"module:enable"}
	if w.feature("rum") || w.feature("profiles") || c["cron_metrics"] == "yes" {
		modules = append(modules, "Perspective_Observability")
	}
	if c["server_module"] != "" {
		modules = append(modules, "Perspective_"+c["server_module"])
	}
	if len(modules) > 1 {
		if _, err = w.app(false, modules...); err != nil {
			return err
		}
	}
	if _, err = w.app(false, "setup:upgrade"); err != nil {
		return err
	}
	if c["compile"] == "yes" {
		if _, err = w.app(false, "setup:di:compile"); err != nil {
			return err
		}
		if _, err = w.app(false, append([]string{"setup:static-content:deploy", "-f"}, strings.Fields(c["locales"])...)...); err != nil {
			return err
		}
	}
	if c["magento_mode"] == "production" {
		path := filepath.Join(c["magento_root"], "pub/static/deployed_version.txt")
		for _, flag := range []string{"-s", "-r"} {
			if err = w.quiet("runuser", "-u", c["user"], "--", "test", flag, path); err != nil {
				return errors.New("static deployment did not produce a readable deployed_version.txt; maintenance retained")
			}
		}
	}
	if w.feature("rum") {
		if _, err = w.app(false, "config:set", "observability/browser/enabled", "1"); err != nil {
			return err
		}
		if c["nginx"] != "yes" {
			w.say("Підключіть /__observability/rum у reverse proxy магазину.")
		}
	}
	_, err = w.app(false, "cache:flush")
	return err
}
func (w *Wizard) supervisor(t *transaction) error {
	c := w.Config
	path := c["supervisor_config"]
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(raw), "\n")
	prefix := filepath.Join(c["agent_root"], "run-with-telemetry")
	pattern := regexp.MustCompile(`^\s*command\s*=\s*`)
	n := 0
	for i, line := range lines {
		m := pattern.FindStringIndex(line)
		if m == nil || !strings.Contains(line, filepath.Join(c["magento_root"], "bin/magento")) || !strings.Contains(line, "queue:consumers:start") {
			continue
		}
		n++
		if !strings.Contains(line, prefix) {
			lines[i] = line[:m[1]] + prefix + " " + line[m[1]:]
		}
	}
	if n == 0 {
		return errors.New("no matching Magento consumer command in Supervisor file")
	}
	src := filepath.Join(w.Work, "supervisor.conf")
	if err = os.WriteFile(src, []byte(strings.Join(lines, "")), 0600); err != nil {
		return err
	}
	return t.installOriginalMode(src, path, 0644)
}

package wizard

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/nginx"
)

func (w *Wizard) dumpFPM() (string, error) {
	path := filepath.Join(w.Work, "fpm-pools")
	c := w.Config
	b, err := w.capture(true, c["fpm_bin"], "-F", "-O", "-tt", "-y", c["fpm_config"])
	if err != nil {
		return "", errors.New("FPM configuration check failed; inspect its local error log")
	}
	return path, hostconfig.Write(path, b, 0600)
}
func (w *Wizard) checkFPM(action, mode string) error {
	if err := w.save(w.settingsPath()); err != nil {
		return err
	}
	path, err := w.dumpFPM()
	if err != nil {
		return err
	}
	return fpm.Run([]string{action, w.settingsPath(), path, mode}, w.output, w.log)
}
func (w *Wizard) fpmStatus(t *transaction) error {
	c := w.Config
	dest := filepath.Join(c["fpm_pool_dir"], "zz-observability-status-"+c["project"]+".conf")
	if c["metric_fpm"] != "yes" {
		return t.remove(dest)
	}
	path := filepath.Join(w.Work, "fpm-status.conf")
	if err := fpm.Run([]string{"fpm-status", w.settingsPath(), path}, w.output, w.log); err != nil {
		return err
	}
	return t.install(path, dest, 0644, 0, 0)
}
func (w *Wizard) fragments(t *transaction, shared bool) error {
	c := w.Config
	path := filepath.Join(w.Work, "fpm.conf")
	if err := fpm.Run([]string{"fpm", w.settingsPath(), c["agent_root"], path}, w.output, w.log); err != nil {
		return err
	}
	unit := filepath.Join(w.Work, "otel-fpm-service.conf")
	isolated := w.feature("otel") && c["fpm_mode"] == "isolated"
	if isolated {
		conf := filepath.Join(w.Work, "otel-isolated-fpm.conf")
		var b bytes.Buffer
		if err := fpm.Run([]string{"otel-isolated-fpm-plan", w.settingsPath(), conf, unit}, &b, w.log); err != nil {
			return err
		}
		var p map[string]string
		if err := json.Unmarshal(b.Bytes(), &p); err != nil {
			return err
		}
		c["fpm_service"], c["fpm_config"], c["fpm_pool_dir"] = p["service"], p["config"], p["pool_dir"]
		if err := t.install(conf, c["fpm_config"], 0644, 0, 0); err != nil {
			return err
		}
		if err := w.save(w.settingsPath()); err != nil {
			return err
		}
	} else if err := w.fpmStatus(t); err != nil {
		return err
	}
	if err := t.install(path, filepath.Join(c["fpm_pool_dir"], "zz-observability-"+c["project"]+".conf"), 0644, 0, 0); err != nil {
		return err
	}
	if shared {
		return w.installSharedFPM(t)
	}
	if w.fork() && !isolated {
		dump, err := w.dumpFPM()
		if err != nil {
			return err
		}
		if err = fpm.Run([]string{"otel-fpm-override", w.settingsPath(), dump, unit}, w.output, w.log); err != nil {
			return err
		}
	}
	if isolated || w.fork() {
		if err := t.install(unit, filepath.Join("/etc/systemd/system", c["fpm_service"]+".d", "observability-"+c["project"]+".conf"), 0644, 0, 0); err != nil {
			return err
		}
	}
	if w.fork() {
		return nil
	}
	for _, unit := range strings.Fields(c["consumers"]) {
		src := filepath.Join(w.Work, "consumer.conf")
		if err := hostconfig.Write(src, []byte("[Service]\nEnvironmentFile="+filepath.Join(c["agent_root"], "php.env")+"\n"), 0644); err != nil {
			return err
		}
		if err := t.install(src, filepath.Join("/etc/systemd/system", unit+".d", "observability-"+c["project"]+".conf"), 0644, 0, 0); err != nil {
			return err
		}
	}
	return w.supervisor(t)
}
func (w *Wizard) nginxInstall(t *transaction, dir string) (bool, error) {
	var files bytes.Buffer
	if err := nginx.Run([]string{"nginx-plan-files", dir}, &files); err != nil {
		return false, err
	}
	if files.Len() == 0 {
		return false, nil
	}
	paths := strings.Split(strings.TrimSuffix(files.String(), "\x00"), "\x00")
	for i := 0; i < len(paths); i += 2 {
		if err := t.install(paths[i], paths[i+1], 0644, 0, 0); err != nil {
			return false, err
		}
	}
	return true, w.run(w.Config["nginx_bin"], "-t", "-c", w.Config["nginx_main"])
}
func (w *Wizard) restartConsumers() error {
	if w.fork() {
		return nil
	}
	for _, unit := range strings.Fields(w.Config["consumers"]) {
		if err := w.run("systemctl", "restart", unit); err != nil {
			return err
		}
	}
	if w.Config["supervisor_config"] != "" {
		if err := w.run("supervisorctl", "reread"); err != nil {
			return err
		}
		for _, group := range strings.Fields(w.Config["supervisor_groups"]) {
			if err := w.run("supervisorctl", "update", group); err != nil {
				return err
			}
			if err := w.run("supervisorctl", "restart", group+":*"); err != nil {
				return err
			}
		}
	}
	return nil
}

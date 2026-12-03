package wizard

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/nginx"
	"victoria/observability-agent/internal/rabbitmq"
)

type preparedServices struct {
	active, enabled, planned                                        []string
	unitsStarted, fpmActive, fpmAttempt, nginxReload, brokerRestart bool
}

func (w *Wizard) installUnits(t *transaction, s *preparedServices) error {
	c := w.Config
	units := w.units()
	for _, component := range strings.Fields("collector vmagent rum profiles node redis mysql fpm opensearch blackbox") {
		unit := "observability-" + c["project"] + "-" + component + ".service"
		path := filepath.Join("/etc/systemd/system", unit)
		if !present(path) {
			continue
		}
		if w.quiet("systemctl", "is-enabled", "--quiet", unit) == nil {
			s.enabled = append(s.enabled, unit)
		}
		if w.quiet("systemctl", "is-active", "--quiet", unit) == nil {
			s.active = append(s.active, unit)
			if err := w.run("systemctl", "stop", unit); err != nil {
				return err
			}
		}
		if !slices.Contains(units, unit) {
			if err := w.run("systemctl", "disable", unit); err != nil {
				return err
			}
			if err := t.remove(path); err != nil {
				return err
			}
		}
	}
	for _, unit := range units {
		path := filepath.Join(c["agent_root"], "systemd", unit)
		if !present(path) {
			path = filepath.Join(c["agent_root"], "exporters", unit)
		}
		if err := t.install(path, filepath.Join("/etc/systemd/system", unit), 0644, 0, 0); err != nil {
			return err
		}
	}
	s.planned = units
	return nil
}
func (w *Wizard) prepareNginx(t *transaction, s *preparedServices) error {
	c := w.Config
	if c["metric_nginx"] != "yes" || c["nginx_status_mode"] != "managed" {
		return nil
	}
	dir := filepath.Join(t.dir, "nginx-status")
	if err := nginx.Run([]string{"nginx-status-prepare", w.settingsPath(), dir}, w.output); err != nil {
		return err
	}
	changed, err := w.nginxInstall(t, dir)
	if err != nil {
		return err
	}
	if changed {
		s.nginxReload = true
		if err = w.reloadNginx(); err != nil {
			return err
		}
		if err = nginx.Run([]string{"nginx-reload-check", filepath.Join(dir, "nginx-plan.json")}, w.output); err != nil {
			return err
		}
	}
	if err = nginx.Run([]string{"nginx-status-check", w.settingsPath()}, w.output); err != nil || !changed {
		return err
	}
	var b bytes.Buffer
	if err = nginx.Run([]string{"nginx-status-receipt-path", w.settingsPath()}, &b); err != nil {
		return err
	}
	return t.install(filepath.Join(dir, "receipt.json"), strings.TrimSpace(b.String()), 0600, 0, 0)
}
func (w *Wizard) broker(args ...string) error { return rabbitmq.Run(args, w.output) }
func (w *Wizard) prepareBroker(t *transaction, s *preparedServices) error {
	c := w.Config
	if c["metric_rabbitmq"] != "yes" || c["rabbitmq_mode"] != "managed" {
		return nil
	}
	dir := filepath.Join(t.dir, "rabbitmq")
	preview := filepath.Join(w.Work, "rabbitmq-preview/plan.json")
	plan := filepath.Join(dir, "plan.json")
	if err := w.broker("rabbitmq-plan-check", w.settingsPath(), preview); err != nil {
		return err
	}
	if err := w.broker("rabbitmq-prepare", w.settingsPath(), dir); err != nil {
		return err
	}
	var old, new struct{ Restart bool }
	if err := hostconfig.Read(preview, &old); err != nil {
		return err
	}
	if err := hostconfig.Read(plan, &new); err != nil {
		return err
	}
	if new.Restart && !old.Restart {
		return errors.New("RabbitMQ changed after confirmation; restart was not approved")
	}
	if err := w.broker("rabbitmq-plan-check", w.settingsPath(), plan); err != nil {
		return err
	}
	var b bytes.Buffer
	if err := rabbitmq.Run([]string{"rabbitmq-plan-files", dir}, &b); err != nil {
		return err
	}
	receipt := filepath.Join(t.dir, "managed-after.json")
	if b.Len() > 0 {
		if err := w.broker("rabbitmq-journal-begin", w.settingsPath(), t.dir, ""); err != nil {
			return err
		}
		fields := strings.Split(strings.TrimSuffix(b.String(), "\x00"), "\x00")
		for i := 0; i < len(fields); i += 2 {
			if err := w.broker("rabbitmq-install-file", dir, fields[i], receipt); err != nil {
				return err
			}
		}
		if err := w.broker("rabbitmq-plan-check", w.settingsPath(), plan, "applied"); err != nil {
			return err
		}
		if err := w.broker("rabbitmq-journal-step", t.dir, "applying", "rabbitmq-restart"); err != nil {
			return err
		}
		s.brokerRestart = true
		if err := w.run("systemctl", "restart", c["rabbitmq_service"]); err != nil {
			return err
		}
	}
	if err := w.broker("rabbitmq-ready", w.settingsPath(), plan); err != nil {
		return err
	}
	if b.Len() > 0 {
		return w.broker("rabbitmq-install-receipt", dir, receipt)
	}
	return nil
}
func (w *Wizard) undoPrepare(t *transaction, s *preparedServices) error {
	var result error
	add := func(e error) { result = errors.Join(result, e) }
	if present(filepath.Join(t.dir, "deployment.json")) {
		if err := w.broker("rabbitmq-recovery-restore", t.dir); err != nil {
			add(err)
		} else {
			var restart error
			if s.brokerRestart {
				restart = w.run("systemctl", "restart", w.Config["rabbitmq_service"])
			}
			add(restart)
			if restart == nil {
				add(w.broker("rabbitmq-recovery-finish", t.dir))
			}
		}
	}
	baseline := filepath.Join(w.Work, "nginx-restore.json")
	var baselineErr error
	if s.nginxReload {
		baselineErr = nginx.Run([]string{"nginx-reload-baseline", filepath.Join(t.dir, "nginx-status/nginx-plan.json"), baseline}, w.output)
		add(baselineErr)
	}
	if s.unitsStarted {
		for _, unit := range s.planned {
			add(w.run("systemctl", "disable", "--now", unit))
		}
	}
	if err := t.restore(); err != nil {
		return errors.Join(result, err)
	}
	acl := filepath.Join(t.dir, "log-acl.txt")
	if _, err := os.Stat(acl); err == nil {
		add(w.run("setfacl", "--restore="+acl))
	}
	add(w.run("systemctl", "daemon-reload"))
	if s.fpmAttempt {
		if s.fpmActive {
			if err := w.testFPM(); err != nil {
				add(err)
			} else {
				add(w.run("systemctl", "restart", w.Config["fpm_service"]))
			}
		} else {
			add(w.run("systemctl", "stop", w.Config["fpm_service"]))
		}
	}
	for _, unit := range s.enabled {
		add(w.run("systemctl", "enable", unit))
	}
	for _, unit := range s.active {
		add(w.run("systemctl", "start", unit))
	}
	if s.nginxReload && baselineErr == nil {
		err := w.run(w.Config["nginx_bin"], "-t", "-c", w.Config["nginx_main"])
		if err == nil {
			err = w.reloadNginx()
		}
		if err == nil {
			err = nginx.Run([]string{"nginx-reload-check", baseline}, w.output)
		}
		add(err)
	}
	return result
}

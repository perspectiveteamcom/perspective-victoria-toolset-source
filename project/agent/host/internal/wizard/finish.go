package wizard

import (
	"errors"
	"path/filepath"

	"victoria/observability-agent/internal/journal"
	"victoria/observability-agent/internal/nginx"
	"victoria/observability-agent/internal/provision"
)

type activation struct {
	services, nginx bool
}

func (w *Wizard) finish(skip bool) error {
	explicitSkip := skip
	c := w.Config
	if c["prepared"] != "yes" {
		return errors.New("спочатку виконайте підготовку сервера")
	}
	unlock, err := w.acquire(false)
	if err != nil {
		return err
	}
	defer unlock()
	if err = provision.Validate(c); err != nil {
		return err
	}
	if err = w.checkPackages(c["agent_root"]); err != nil {
		return err
	}
	if err = w.checkFPM("fpm-pool-check", "before"); err != nil {
		return err
	}
	if err = w.planCron(); err != nil {
		return err
	}
	if !skip {
		switch w.menu("Magento вже розгорнуто?", "Так: лише підключити моніторинг (модулі вже активні)", "Ні: увімкнути модулі, виконати Magento setup та збірку") {
		case 1:
			skip = true
		case 2:
		default:
			return w.err
		}
	}
	if skip {
		if err = w.checkMagentoFeatures(); err != nil {
			return err
		}
	} else {
		if err = w.deploymentMode(); err != nil {
			return err
		}
		w.say("Magento перейде в maintenance. Майстер оновить модулі та базу даних через setup:upgrade.")
	}
	shared, err := w.sharedFPM()
	if err != nil {
		return err
	}
	if !w.yes("Виконати завершення після Composer?", false) {
		return w.err
	}
	t, err := newTransaction(w.State)
	if err != nil {
		return err
	}
	a := activation{}
	c["finished"] = "no"
	if err = w.save(filepath.Join(w.State, "settings.json")); err != nil {
		return err
	}
	err = w.withRollback(func() error { return w.activate(t, &a, skip, shared) }, func() error { return w.undoActivation(t, a) })
	if err != nil {
		return err
	}
	w.say("Підключення завершено. Резервні копії: " + t.dir)
	if !explicitSkip {
		return w.statusWithRetention(t.dir)
	}
	return w.status()
}
func (w *Wizard) activate(t *transaction, a *activation, skip, shared bool) error {
	c := w.Config
	if err := w.save(w.settingsPath()); err != nil {
		return err
	}
	if err := w.fragments(t, shared); err != nil {
		return err
	}
	rum := false
	if c["nginx"] == "yes" {
		dir := filepath.Join(w.Work, "rum-nginx")
		if err := nginx.Run([]string{"nginx-rum-plan", w.settingsPath(), dir}, w.output); err != nil {
			return err
		}
		var err error
		rum, err = w.nginxInstall(t, dir)
		if err != nil {
			return err
		}
	}
	if err := w.testFPM(); err != nil {
		return err
	}
	if err := w.checkFPM("fpm-pool-check", "telemetry"); err != nil {
		return err
	}
	if err := w.configureCron(t); err != nil {
		return err
	}
	if !skip {
		if err := w.deploy(); err != nil {
			return err
		}
	}
	if err := w.run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	a.services = true
	if err := w.restartFPM("telemetry"); err != nil {
		return err
	}
	if err := w.restartConsumers(); err != nil {
		return err
	}
	if rum {
		a.nginx = true
		if err := w.reloadNginx(); err != nil {
			return err
		}
	}
	if !skip && c["maintenance_owned"] == "yes" {
		if _, err := w.app(false, "maintenance:disable"); err != nil {
			return err
		}
		c["maintenance_owned"] = "no"
	}
	if w.feature("otel") && c["fpm_mode"] == "isolated" {
		c["fpm_mode"] = "existing"
	}
	if w.fork() {
		c["runtime_applied"] = "yes"
	}
	c["finished"] = "yes"
	return w.save(filepath.Join(w.State, "settings.json"))
}
func (w *Wizard) testFPM() error {
	c := w.Config
	return w.run(c["fpm_bin"], "-F", "-O", "-t", "-y", c["fpm_config"])
}
func (w *Wizard) restartFPM(mode string) error {
	unit := w.Config["fpm_service"]
	if err := w.run("systemctl", "restart", unit); err != nil {
		return err
	}
	if err := w.run("systemctl", "is-active", "--quiet", unit); err != nil {
		return err
	}
	return w.checkFPM("fpm-worker-check", mode)
}
func (w *Wizard) reloadNginx() error {
	return w.run(w.Config["nginx_bin"], "-s", "reload", "-c", w.Config["nginx_main"])
}
func (w *Wizard) undoActivation(t *transaction, a activation) error {
	cron := w.restoreCron(t)
	if err := journal.Check(t.dir); err != nil {
		return errors.Join(err, cron)
	}
	baseline := filepath.Join(w.Work, "rollback-nginx.json")
	var nginxErr error
	if a.nginx {
		nginxErr = nginx.Run([]string{"nginx-reload-baseline", filepath.Join(w.Work, "rum-nginx/nginx-plan.json"), baseline, w.settingsPath()}, w.output)
	}
	if err := t.restore(); err != nil {
		return errors.Join(err, cron, nginxErr)
	}
	if a.nginx && nginxErr == nil {
		nginxErr = w.run(w.Config["nginx_bin"], "-t", "-c", w.Config["nginx_main"])
		if nginxErr == nil {
			nginxErr = w.reloadNginx()
		}
		if nginxErr == nil {
			nginxErr = nginx.Run([]string{"nginx-reload-check", baseline}, w.output)
		}
	}
	if a.services {
		return errors.Join(nginxErr, cron, w.run("systemctl", "daemon-reload"), w.run("systemctl", "restart", w.Config["fpm_service"]), w.restartConsumers())
	}
	return errors.Join(nginxErr, cron)
}

package wizard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
	"victoria/observability-agent/internal/magento"
	"victoria/observability-agent/internal/provision"
	"victoria/observability-agent/internal/sqlprobe"
)

// Update only the installed Collector. A newer bundle may have different PHP
// settings, so do not persist any of its defaults over the running installation.
func (w *Wizard) updateCronMetrics() error {
	unlock, err := w.acquire(false)
	if err != nil {
		return err
	}
	defer unlock()
	c, err := hostconfig.Load(filepath.Join(w.State, "settings.json"))
	if err != nil || c["project"] != w.Config["project"] || c["prepared"] != "yes" {
		return errors.New("спочатку виконайте підготовку агента для цього проєкту")
	}
	w.Config = c
	enabled := c["cron_metrics"] == "yes"
	if err := w.configureCronMetrics(); err != nil {
		return err
	}
	if c["cron_metrics"] == "yes" {
		if err := magento.CheckCronModule(c["magento_root"]); err != nil {
			return fmt.Errorf("%w. Встановіть perspective/module-observability:^1.2 через Composer та увімкніть Perspective_Observability під час deployment", err)
		}
		if err := w.checkBaseModule(); err != nil {
			return err
		}
	} else if !enabled {
		w.say("Збір метрик Magento cron вже вимкнено.")
		return w.err
	} else {
		w.say("Збір метрик cron буде вимкнено. Майстер вилучить пароль читача з активної конфігурації.")
	}
	unit := "observability-" + c["project"] + "-collector.service"
	if !w.yes("Застосувати зміни та перезапустити лише "+unit+"?", false) {
		return w.err
	}
	if err := w.run("systemctl", "is-active", "--quiet", unit); err != nil {
		return fmt.Errorf("служба %s не активна: %w", unit, err)
	}
	owner, _, err := account(c["agent_user"])
	if err != nil {
		return err
	}
	if owner.uid == 0 {
		return errors.New("Collector має працювати від непривілейованого користувача")
	}
	t, err := newTransaction(w.State)
	if err != nil {
		return err
	}
	w.say("Резервна копія: " + t.dir)
	if err := w.installCronMetrics(t, unit, owner.gid); err != nil {
		return err
	}
	w.say("Конфігурацію Collector оновлено.")
	if c["cron_metrics"] == "yes" {
		return w.cronRetention(t.dir)
	}
	return w.err
}

func (w *Wizard) installCronMetrics(t *transaction, unit string, gid int) error {
	c := w.Config
	collector := filepath.Join(c["agent_root"], "collector.yaml")
	secret := filepath.Join(c["agent_root"], "cron-db-password")
	for _, path := range []string{collector, secret} {
		if _, err := journal.StateOf(path); err != nil {
			return err
		}
	}
	if err := provision.StageCron(w.Work, c); err != nil {
		return err
	}
	if err := w.save(w.settingsPath()); err != nil {
		return err
	}
	restart := func() error {
		if err := w.run("systemctl", "restart", unit); err != nil {
			return err
		}
		return w.run("systemctl", "is-active", "--quiet", unit)
	}
	restarting := false
	return w.withRollback(func() error {
		if c["cron_metrics"] == "yes" {
			if err := t.install(filepath.Join(w.Work, "cron-db-password"), secret, 0640, os.Geteuid(), gid); err != nil {
				return err
			}
			if err := sqlprobe.Run([]string{"cron-db-probe", w.settingsPath()}, w.output); err != nil {
				return err
			}
		}
		staged := filepath.Join(w.Work, "collector.yaml")
		if err := w.validateCollector(staged); err != nil {
			return err
		}
		if err := t.installOriginalMode(staged, collector, 0640); err != nil {
			return err
		}
		restarting = true
		if err := restart(); err != nil {
			return err
		}
		if c["cron_metrics"] != "yes" {
			if err := t.remove(secret); err != nil {
				return err
			}
		}
		return t.install(w.settingsPath(), filepath.Join(w.State, "settings.json"), 0600, os.Geteuid(), os.Getegid())
	}, func() error {
		if err := t.restore(); err != nil {
			return err
		}
		if restarting {
			return restart()
		}
		return nil
	})
}

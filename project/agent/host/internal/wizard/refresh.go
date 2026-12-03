package wizard

import (
	"errors"
	"os"
	"path/filepath"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
)

func (t *transaction) installOriginalMode(src, dest string, mode uint32) error {
	path, err := hostconfig.Resolve(dest)
	if err != nil {
		return err
	}
	old, err := journal.StateOf(path)
	if err != nil {
		return err
	}
	if old != nil {
		return t.install(src, path, old.Mode, old.UID, old.GID)
	}
	return t.install(src, path, mode, 0, 0)
}
func (w *Wizard) validateCollector(config string) error {
	c := w.Config
	env, err := hostconfig.EnvironmentFile(filepath.Join(c["agent_root"], "agent.env"))
	if err != nil {
		return err
	}
	cmd := w.command(filepath.Join(c["bin_dir"], "otelcol-contrib"), "validate", "--config="+config)
	cmd.Env = os.Environ()
	for _, k := range env.Keys {
		cmd.Env = append(cmd.Env, k+"="+env.Values[k])
	}
	return cmd.Run()
}
func (w *Wizard) refresh() error {
	unlock, err := w.acquire(false)
	if err != nil {
		return err
	}
	defer unlock()
	c := w.Config
	if err = w.checkPackages(w.Source); err != nil {
		return err
	}
	if err = w.save(w.settingsPath()); err != nil {
		return err
	}
	stage := filepath.Join(w.Work, "trace-refresh")
	if err = fpm.Run([]string{"prepare-trace-refresh", w.settingsPath(), filepath.Join(w.Source, "collector.yaml"), stage}, w.output, w.log); err != nil {
		return err
	}
	collector := filepath.Join(stage, "collector.yaml")
	if err = w.validateCollector(collector); err != nil {
		return err
	}
	t, err := newTransaction(w.State)
	if err != nil {
		return err
	}
	restart := func() error {
		return errors.Join(w.run("systemctl", "restart", "observability-"+c["project"]+"-collector.service"), w.run("systemctl", "restart", c["fpm_service"]))
	}
	return w.withRollback(func() error {
		root := c["agent_root"]
		files := []struct {
			src, dest string
			mode      uint32
		}{{collector, filepath.Join(root, "collector.yaml"), 0640}, {filepath.Join(stage, "php.env"), filepath.Join(root, "php.env"), 0644}, {filepath.Join(stage, "fpm.conf"), filepath.Join(c["fpm_pool_dir"], "zz-observability-"+c["project"]+".conf"), 0644}, {filepath.Join(w.Source, "otel-fork.json"), filepath.Join(root, "otel-fork.json"), 0644}}
		for _, f := range files {
			if err := t.installOriginalMode(f.src, f.dest, f.mode); err != nil {
				return err
			}
		}
		if p := filepath.Join(stage, "fpm-main.conf"); present(p) {
			if err := t.installOriginalMode(p, c["fpm_config"], 0644); err != nil {
				return err
			}
		}
		if err := w.run("runuser", "-u", c["agent_user"], "--", "test", "-r", files[0].dest); err != nil {
			return err
		}
		if err := w.testFPM(); err != nil {
			return err
		}
		if err := restart(); err != nil {
			return err
		}
		return w.checkFPM("fpm-worker-check", "telemetry")
	}, func() error {
		if err := t.restore(); err != nil {
			return err
		}
		return restart()
	})
}

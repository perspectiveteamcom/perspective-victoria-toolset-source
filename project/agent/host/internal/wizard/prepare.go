package wizard

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/metricsources"
	"victoria/observability-agent/internal/provision"
	"victoria/observability-agent/internal/sqlprobe"
)

func (w *Wizard) ingress() error {
	paths := []string{"/v1/logs", "/prometheus/api/v1/write"}
	if w.feature("traces") {
		paths = append(paths, "/v1/traces")
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, p := range paths {
		req, err := http.NewRequestWithContext(w.ctx, "GET", strings.TrimRight(w.Config["endpoint"], "/")+p, nil)
		if err != nil {
			return err
		}
		r, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("central ingress %s: %w", p, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			return fmt.Errorf("central ingress %s returned HTTP %d, expected 401 without credentials", p, r.StatusCode)
		}
	}
	return nil
}
func (w *Wizard) prepare() error {
	unlock, err := w.acquire(false)
	if err != nil {
		return err
	}
	defer unlock()
	previous := filepath.Join(w.Work, "previous-settings.json")
	b, err := os.ReadFile(filepath.Join(w.State, "settings.json"))
	if os.IsNotExist(err) {
		b = []byte("{}\n")
	} else if err != nil {
		return err
	}
	if err = hostconfig.Write(previous, b, 0600); err != nil {
		return err
	}
	if err = w.Configure(); err != nil {
		return err
	}
	c := w.Config
	if _, err = exec.LookPath(c["fpm_bin"]); err != nil {
		return err
	}
	for _, key := range []string{"fpm_pool_dir", "fpm_config"} {
		st, err := os.Stat(c[key])
		if err != nil || key == "fpm_pool_dir" && !st.IsDir() || key == "fpm_config" && !st.Mode().IsRegular() {
			return errors.New("invalid FPM path: " + c[key])
		}
	}
	if err = w.quiet("systemctl", "cat", c["fpm_service"]); err != nil {
		return errors.New("configured FPM service does not exist")
	}
	version, err := w.capture(true, c["fpm_bin"], "-v")
	if err != nil || !strings.Contains(string(version), "PHP "+c["php_version"]+".") {
		return errors.New("CLI and FPM must use the same PHP version")
	}
	if err = w.packages("curl", "getfacl", "setfacl"); err != nil {
		return err
	}
	if err = w.ingress(); err != nil {
		return err
	}
	t, err := newTransaction(w.State)
	if err != nil {
		return err
	}
	s := preparedServices{}
	if err = w.withRollback(func() error { return w.prepareFiles(t, &s, previous) }, func() error { return w.undoPrepare(t, &s) }); err != nil {
		return fmt.Errorf("Підготовку не завершено. Composer поки не запускайте. Резервна копія: %s. Перевірте стан через setup --recovery-report. Причина: %w", t.dir, err)
	}
	if err = w.broker("rabbitmq-journal-step", t.dir, "committed", "prepare-complete"); err != nil {
		return fmt.Errorf("agents are running; verify recovery report for %s: %w", t.dir, err)
	}
	w.say("Підготовку сервера завершено. Резервна копія: " + t.dir)
	return w.composer()
}
func (w *Wizard) prepareFiles(t *transaction, s *preparedServices, previous string) error {
	c := w.Config
	owner, err := w.agentAccount()
	if err != nil {
		return err
	}
	stage := filepath.Join(w.Work, "agent")
	if err = provision.Stage(w.Source, stage, c); err != nil {
		return err
	}
	if w.feature("infrastructure") {
		if err = metricsources.Run([]string{"metrics", w.settingsPath(), stage, previous}, w.output); err != nil {
			return err
		}
	}
	if err = metricsources.ExistingNode(c); err != nil {
		return err
	}
	if err = sqlprobe.Run([]string{"mysql-probe", w.settingsPath(), stage}, w.output); err != nil {
		return err
	}
	if err = w.publishBundle(t, stage, owner); err != nil {
		return err
	}
	if err = w.configureAccess(t); err != nil {
		return err
	}
	if err = w.preparePHP(t); err != nil {
		return err
	}
	if w.fork() {
		if err = w.verifyPrivatePHP(); err != nil {
			return err
		}
	}
	if err = w.validateCollector(filepath.Join(c["agent_root"], "collector.yaml")); err != nil {
		return err
	}
	if c["cron_metrics"] == "yes" {
		if err = sqlprobe.Run([]string{"cron-db-probe", w.settingsPath()}, w.output); err != nil {
			return err
		}
	}
	if err = w.run(filepath.Join(c["bin_dir"], "vmagent-prod"), "-promscrape.config="+filepath.Join(c["agent_root"], "scrape.yml"), "-promscrape.config.dryRun"); err != nil {
		return err
	}
	if err = w.installUnits(t, s); err != nil {
		return err
	}
	if err = w.ports(false); err != nil {
		return err
	}
	if err = w.fpmStatus(t); err != nil {
		return err
	}
	if err = w.testFPM(); err != nil {
		return err
	}
	s.fpmActive = w.quiet("systemctl", "is-active", "--quiet", c["fpm_service"]) == nil
	mode := "prepare"
	if w.fork() && c["runtime_applied"] != "yes" {
		mode = "before-activation"
	}
	s.fpmAttempt = true
	if err = w.restartFPM(mode); err != nil {
		return err
	}
	c["php_runtime_ready"] = "yes"
	if err = w.run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	s.unitsStarted = true
	if err = w.run("systemctl", append([]string{"enable", "--now"}, s.planned...)...); err != nil {
		return err
	}
	if err = w.prepareNginx(t, s); err != nil {
		return err
	}
	if err = w.prepareBroker(t, s); err != nil {
		return err
	}
	c["prepared"], c["finished"] = "yes", "no"
	return w.save(filepath.Join(w.State, "settings.json"))
}

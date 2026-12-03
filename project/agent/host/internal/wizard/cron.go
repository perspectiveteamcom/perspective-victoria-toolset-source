package wizard

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
	"victoria/observability-agent/internal/magento"
)

func (w *Wizard) menu(title string, choices ...string) int {
	w.say(title)
	for i, c := range choices {
		w.say(fmt.Sprintf("  %d. %s", i+1, c))
	}
	w.say("  0. Вихід")
	for w.err == nil {
		v, err := strconv.Atoi(w.ask("Номер", "0", false))
		if err == nil && v >= 0 && v <= len(choices) {
			return v
		}
	}
	return 0
}

type crontab struct {
	text   string
	absent bool
}

func (w *Wizard) crontab() (crontab, error) {
	cmd := w.command("crontab", "-u", w.Config["user"], "-l")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	if err := cmd.Run(); err != nil {
		if strings.Contains(strings.ToLower(stderr.String()), "no crontab") {
			return crontab{absent: true}, nil
		}
		return crontab{}, errors.New("cannot read Magento deployment user's crontab")
	}
	return crontab{text: stdout.String()}, nil
}
func (w *Wizard) planCron() error {
	c := w.Config
	if c["cron"] != "yes" {
		return nil
	}
	current, err := w.crontab()
	if err != nil {
		return err
	}
	_, count := magento.Cron(current.text, c, false)
	if count != 0 {
		w.say(fmt.Sprintf("Знайдено завдань Magento cron: %d.", count))
		return nil
	}
	switch w.menu("Як запускається cron цього магазину?", "Створити cron через Magento cron:install до deployment", "Зовнішній cron: підключу php.env окремо", "Не налаштовувати cron") {
	case 1:
		c["create_cron"] = "yes"
	case 2:
		c["cron"] = "no"
		w.say("Для зовнішнього cron додайте перед командою " + filepath.Join(c["agent_root"], "run-with-telemetry"))
	case 3:
		c["cron"] = "no"
		c["create_cron"] = "no"
	default:
		return errors.New("завершення скасовано до deployment")
	}
	return w.err
}
func (w *Wizard) configureCron(t *transaction) error {
	c := w.Config
	if c["cron"] != "yes" {
		return nil
	}
	if err := w.packages("crontab"); err != nil {
		return err
	}
	current, err := w.crontab()
	if err != nil {
		return err
	}
	before := filepath.Join(t.dir, "crontab.before")
	if err = hostconfig.Write(before, []byte(current.text), 0600); err != nil {
		return err
	}
	if current.absent {
		if err = hostconfig.Write(filepath.Join(t.dir, "crontab.absent"), nil, 0600); err != nil {
			return err
		}
	}
	next, count := magento.Cron(current.text, c, false)
	expected := before
	last := filepath.Join(t.dir, "crontab.last-installed")
	if count == 0 && c["create_cron"] == "yes" {
		live, err := w.crontab()
		if err != nil {
			return err
		}
		if live != current {
			return errors.New("crontab changed outside setup")
		}
		if _, err = w.app(false, "cron:install"); err != nil {
			return err
		}
		current, err = w.crontab()
		if err != nil {
			return err
		}
		if err = hostconfig.Write(last, []byte(current.text), 0600); err != nil {
			return err
		}
		expected = last
		next, count = magento.Cron(current.text, c, false)
	}
	if count == 0 {
		return errors.New("Magento cron was not found; verify application path and scheduler")
	}
	live, err := w.crontab()
	if err != nil {
		return err
	}
	if live != current {
		return errors.New("independent crontab edit preserved")
	}
	pending := filepath.Join(t.dir, "crontab.pending")
	if err = hostconfig.Write(pending, []byte(next), 0600); err != nil {
		return err
	}
	// A Magento-created crontab may precede our first managed write.
	if err = journal.CronIntent(t.dir, expected, pending); err != nil {
		return err
	}
	if err = w.run("crontab", "-u", c["user"], pending); err != nil {
		return err
	}
	return os.Rename(pending, last)
}
func (w *Wizard) restoreCron(t *transaction) error {
	last := filepath.Join(t.dir, "crontab.last-installed")
	b, err := os.ReadFile(last)
	hasIntent := present(filepath.Join(t.dir, "cron-intents.json"))
	if os.IsNotExist(err) && !hasIntent {
		return nil
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	live, err := w.crontab()
	if err != nil {
		return err
	}
	before := filepath.Join(t.dir, "crontab.before")
	original, err := os.ReadFile(before)
	if err != nil {
		return err
	}
	absent := present(filepath.Join(t.dir, "crontab.absent"))
	if hasIntent {
		current := filepath.Join(t.dir, "crontab.check")
		if err = hostconfig.Write(current, []byte(live.text), 0600); err != nil {
			return err
		}
		if err = journal.CronCheck(t.dir, current, live.absent); err != nil {
			return err
		}
	}
	if live.text == string(original) && live.absent == absent {
		return nil
	}
	if !hasIntent && (live.absent || live.text != string(b)) {
		return errors.New("independent crontab edit preserved")
	}
	if absent {
		return w.run("crontab", "-u", w.Config["user"], "-r")
	}
	return w.run("crontab", "-u", w.Config["user"], before)
}

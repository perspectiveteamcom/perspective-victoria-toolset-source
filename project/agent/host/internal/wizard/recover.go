package wizard

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
	"victoria/observability-agent/internal/rabbitmq"
)

func (w *Wizard) recover() error {
	unlock, err := w.acquire(true)
	if err != nil {
		return err
	}
	defer unlock()
	records, err := journal.Pending(w.State)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		w.say("Незавершених deployment немає.")
		return nil
	}
	if len(records) != 1 {
		return errors.New("multiple pending deployments require reconciliation")
	}
	if records[0]["kind"] == "rabbitmq_prepare" {
		return w.recoverBroker()
	}
	return errors.New("unsupported deployment journal kind")
}
func (w *Wizard) recoverBroker() error {
	prepare := func() (string, error) {
		var buf bytes.Buffer
		err := rabbitmq.Run([]string{"rabbitmq-recovery-plan", w.State, "", w.Work}, &buf)
		return strings.TrimSpace(buf.String()), err
	}
	dir, err := prepare()
	if err != nil {
		return err
	}
	if dir == "" {
		return errors.New("missing pending RabbitMQ journal")
	}
	c, err := hostconfig.Load(w.settingsPath())
	if err != nil {
		return err
	}
	w.say("Буде відновлено приватну конфігурацію RabbitMQ з " + dir + " і перезапущено " + c["rabbitmq_service"] + ". Клієнти AMQP мають перепідключитися.")
	if !w.yes("Відновити RabbitMQ та перезапустити брокер?", false) {
		return w.err
	}
	verify := func() error {
		again, err := prepare()
		if err != nil {
			return err
		}
		if again != dir {
			return errors.New("pending RabbitMQ journal changed")
		}
		return nil
	}
	if err = verify(); err != nil {
		return err
	}
	if err = w.broker("rabbitmq-recovery-restore", dir); err != nil {
		return err
	}
	if err = verify(); err != nil {
		return err
	}
	if err = w.broker("rabbitmq-journal-step", dir, "rolling_back", "rabbitmq-restart-restore"); err != nil {
		return err
	}
	if err = w.run("systemctl", "restart", c["rabbitmq_service"]); err != nil {
		return err
	}
	if err = w.broker("rabbitmq-ready", w.settingsPath(), filepath.Join(dir, "rabbitmq/plan.json"), "restore"); err != nil {
		return err
	}
	return w.broker("rabbitmq-recovery-finish", dir)
}

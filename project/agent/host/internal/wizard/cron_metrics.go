package wizard

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/magento"
	"victoria/observability-agent/internal/sqlprobe"
)

// The SQL reader runs on one node per Magento database, independently of
// the local crontab wrapper, tracing adapter and mysqld_exporter.
func (w *Wizard) configureCronMetrics() error {
	c := w.Config
	w.choice("cron_metrics", "Збирати метрики Magento cron і heartbeat з cron_schedule через SQL на цьому вузлі?", c["cron_metrics"] == "yes")
	if w.err != nil {
		return w.err
	}
	if c["cron_metrics"] != "yes" {
		for _, key := range strings.Fields("cron_db_host cron_db_tcp cron_db_name cron_table_prefix cron_db_user cron_db_password cron_db_tls") {
			delete(c, key)
		}
		return nil
	}
	w.say("Достатньо одного Collector на спільну БД. Потрібен окремий користувач із SELECT лише на таблицю cron_schedule з її префіксом. Див. mysql-monitoring.md.")
	w.say("Потрібен активний Perspective_Observability (^1.2) і запуск групи observability щохвилини. Для графіка за добу потрібно 1500 хв зберігання історії та 24 години безперервних перевірок.")

	defaults, err := sqlprobe.CronDefaults(c)
	if err != nil {
		w.say("Не вдалося прочитати параметри БД з app/etc/env.php. Введіть їх вручну.")
	}
	for key, value := range defaults {
		if _, saved := c[key]; !saved && value != "" {
			c[key] = value
		}
	}
	host, port, user, tls := c["cron_db_host"], c["cron_db_tcp"], c["cron_db_user"], c["cron_db_tls"]
	w.field("cron_db_host", "Хост БД Magento (TCP)", "127.0.0.1")
	w.field("cron_db_tcp", "TCP-порт БД Magento", "3306")
	w.field("cron_db_name", "Назва БД Magento", "")
	w.field("cron_table_prefix", "Префікс таблиць Magento (- без префікса)", "-")
	if c["cron_table_prefix"] == "-" {
		c["cron_table_prefix"] = ""
	}
	w.field("cron_db_user", "Користувач БД для читання cron_schedule", "observability_cron")
	sameEndpoint := host == c["cron_db_host"] && port == c["cron_db_tcp"]
	useTLS := !strings.EqualFold(c["cron_db_host"], "localhost") && !net.ParseIP(c["cron_db_host"]).IsLoopback()
	if sameEndpoint && tls != "" {
		useTLS = tls == "yes"
	}
	w.choice("cron_db_tls", "Вимагати TLS із перевіркою сертифіката БД?", useTLS)
	password := ""
	prompt := "Пароль користувача БД для метрик cron"
	if sameEndpoint && user == c["cron_db_user"] && tls == c["cron_db_tls"] && c["cron_db_password"] != "" {
		password = c["cron_db_password"]
		prompt += " (Enter зберігає попередній)"
	}
	c["cron_db_password"] = w.ask(prompt, password, true)
	if w.err != nil {
		return w.err
	}
	if c["cron_db_password"] == "" {
		return errors.New("для метрик cron потрібен пароль користувача моніторингу")
	}
	if _, err := sqlprobe.Receiver(c); err != nil {
		return err
	}
	w.say(fmt.Sprintf("Collector опитуватиме %s.%scron_schedule кожні 60 с.", c["cron_db_name"], c["cron_table_prefix"]))
	return w.err
}

// Retention is a separate, optional Magento change after Collector activation.
// Checks and --skip-magento pass an empty backup path and never change Magento.
func (w *Wizard) cronRetention(backup string) error {
	plan, err := w.app(true, "observability:cron-retention", "--action=plan", "--no-ansi")
	if err != nil {
		return fmt.Errorf("перевірте наявність observability:cron-retention у Perspective_Observability (^1.2): %w", err)
	}
	sufficient, err := magento.CronRetention([]byte(plan), false, w.output)
	if err != nil || sufficient {
		return err
	}
	if backup == "" || !w.yes("Застосувати показані зміни зберігання історії Magento cron?", false) {
		if w.err != nil {
			return w.err
		}
		return errors.New("Історія cron закоротка для графіка за 24 години. Сирі метрики доступні в Explore. Для зміни строку запустіть setup --cron-metrics")
	}
	path := filepath.Join(backup, "cron-retention-before.json")
	if err := hostconfig.Write(path, []byte(plan), 0600); err != nil {
		return err
	}
	w.say("Збережено попередні параметри Magento cron у " + path)
	after, err := w.appWithInput(strings.NewReader(plan), true, "observability:cron-retention", "--action=apply", "--no-ansi")
	if err != nil {
		return fmt.Errorf("не вдалося застосувати зміни історії cron. Перевірте актуальний план і файл %s: %w", path, err)
	}
	_, err = magento.CronRetention([]byte(after), true, w.output)
	return err
}

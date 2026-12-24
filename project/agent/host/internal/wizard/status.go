package wizard

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/journal"
	"victoria/observability-agent/internal/metricsources"
	"victoria/observability-agent/internal/sqlprobe"
)

func (w *Wizard) units() []string {
	c := w.Config
	names := []string{"collector", "vmagent"}
	if w.feature("rum") {
		names = append(names, "rum")
	}
	if w.feature("profiles") {
		names = append(names, "profiles")
	}
	if w.feature("infrastructure") {
		for _, component := range strings.Fields("node redis mysql fpm opensearch varnish") {
			if c["metric_"+component] != "yes" || component == "node" && c["node_mode"] == "existing" {
				continue
			}
			if component == "varnish" {
				component = "blackbox"
			}
			names = append(names, component)
		}
	}
	for i, component := range names {
		names[i] = "observability-" + c["project"] + "-" + component + ".service"
	}
	return names
}
func (w *Wizard) status() error {
	return w.statusWithRetention("")
}

func (w *Wizard) statusWithRetention(backup string) error {
	if err := journal.Report(w.State, w.output); err != nil {
		return err
	}
	c := w.Config
	if c["php_bin"] == "" {
		w.say("Параметри ще не збережено.")
		return nil
	}
	w.say(fmt.Sprintf("Проєкт %s; підготовлено: %s; завершено: %s", c["project"], c["prepared"], c["finished"]))
	healthy := true
	if err := journal.Guard(w.State); err != nil {
		w.say(err.Error())
		healthy = false
	}
	if st, err := os.Stat(filepath.Join(c["agent_root"], "systemd")); err == nil && st.IsDir() {
		units := w.units()
		if c["fpm_mode"] == "isolated" {
			r, err := fpm.Inspect(c, nil)
			if err != nil || r == nil {
				w.say("Не вдалося перевірити ізольовану службу FPM.")
				healthy = false
			} else {
				units = append(units, r.Service)
			}
		}
		if err := w.run("systemctl", append([]string{"--no-pager", "--full", "status"}, units...)...); err != nil {
			healthy = false
		}
		for _, unit := range units {
			if w.quiet("systemctl", "is-active", "--quiet", unit) != nil {
				w.say("Служба не активна: " + unit)
				healthy = false
			}
		}
	} else {
		w.say("Каталог systemd агента недоступний.")
		healthy = false
	}
	if err := w.run(c["php_bin"], "-v"); err != nil {
		return err
	}
	if w.feature("otel") {
		if c["server_module"] == "ObservabilityOtel" {
			if err := w.run(filepath.Join(c["agent_root"], "php-runtime/otel/launchers/run-cli"), c["php_bin"], "--ri", "opentelemetry"); err != nil {
				return err
			}
		} else if err := w.run(c["php_bin"], "--ri", "curl"); err != nil {
			return err
		}
	}
	if w.feature("profiles") {
		args := []string{"--ri", "excimer"}
		ext := filepath.Join(c["agent_root"], "php-runtime/excimer/excimer.so")
		if w.feature("otel") && present(ext) {
			args = append([]string{"-n", "-d", "extension=" + ext}, args...)
		}
		if err := w.run(c["php_bin"], args...); err != nil {
			return err
		}
	}
	if !w.Diagnostics() {
		healthy = false
	}
	if c["cron_metrics"] == "yes" {
		if err := w.save(w.settingsPath()); err != nil {
			return err
		}
		if err := sqlprobe.Run([]string{"cron-db-probe", w.settingsPath()}, w.output); err != nil {
			return err
		}
	}
	if c["finished"] == "yes" {
		if err := w.checkMagentoFeatures(); err != nil {
			w.say(err.Error())
			healthy = false
		} else if c["cron_metrics"] == "yes" {
			if err := w.cronRetention(backup); err != nil {
				w.say(err.Error())
				healthy = false
			}
		}
	}
	if healthy && c["finished"] == "yes" {
		w.say("\n✅  " + c["project"] + " — моніторинг налаштовано. Локальні перевірки пройдено.\n")
	} else if c["finished"] == "yes" {
		w.say("\n⚠  " + c["project"] + " — перевірте результати діагностики вище.\n")
	}
	return w.err
}
func local(port, path string) ([]byte, error) {
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return nil, errors.New("invalid port")
	}
	b, status, err := metricsources.Fetch("http://127.0.0.1:"+strconv.Itoa(p)+path, 3*time.Second, 4<<20)
	if err != nil || status != 200 {
		return nil, errors.New("endpoint недоступний")
	}
	return b, nil
}

// Prometheus can expose several labelled series for the same metric.
func samples(text []byte, name string) []float64 {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `(?:\{[^\n]*\})?[ \t]+([^ \t\r\n]+)`)
	var values []float64
	for _, m := range pattern.FindAllSubmatch(text, -1) {
		v, err := strconv.ParseFloat(string(m[1]), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil
		}
		values = append(values, v)
	}
	return values
}

func sumText(values []float64) string {
	if len(values) == 0 {
		return "метрика відсутня"
	}
	var sum float64
	for _, v := range values {
		sum += v
	}
	return strconv.FormatFloat(sum, 'g', -1, 64)
}

func (w *Wizard) Diagnostics() bool {
	healthy := true
	c := w.Config
	if c["finished"] != "yes" {
		w.say("НЕ ЗАВЕРШЕНО: спочатку завершіть deployment.")
	}
	for _, check := range metricsources.Checks(c) {
		s := "ПОТРІБНА ПЕРЕВІРКА"
		if check.OK != nil {
			if *check.OK {
				s = "OK"
			} else {
				s = "ПОМИЛКА ДЖЕРЕЛА"
			}
		}
		if check.OK == nil || !*check.OK {
			healthy = false
		}
		w.say(check.Source + ": " + s + " — " + check.Detail)
	}
	for _, probe := range [][4]string{{"mysql", "9104", "/metrics", "mysql_up"}, {"fpm", "9253", "/metrics", "phpfpm_up"}, {"varnish", "9115", "/probe?" + url.Values{"module": {"tcp_connect"}, "target": {c["address_varnish"]}}.Encode(), "probe_success"}} {
		if c["metric_"+probe[0]] != "yes" {
			continue
		}
		b, err := local(probe[1], probe[2])
		if err != nil {
			healthy = false
			w.say(probe[0] + ": endpoint недоступний")
			continue
		}
		values := samples(b, probe[3])
		state := "1"
		for _, v := range values {
			if v != 1 {
				state = "0"
			}
		}
		if len(values) == 0 {
			state = "метрика відсутня"
		}
		if state != "1" {
			healthy = false
		}
		w.say(probe[0] + ": " + probe[3] + " = " + state)
	}
	b, err := local(c["metrics_port"], "/metrics")
	if err != nil {
		healthy = false
		w.say("Collector: лічильники недоступні.")
	} else {
		for _, name := range strings.Fields("otelcol_receiver_accepted_spans otelcol_exporter_sent_spans otelcol_receiver_accepted_log_records otelcol_exporter_sent_log_records") {
			if strings.HasSuffix(name, "_spans") && !w.feature("traces") {
				continue
			}
			values := samples(b, name)
			if len(values) == 0 {
				values = samples(b, name+"_total")
			}
			v := sumText(values)
			w.say(name + ": " + v)
			if len(values) == 0 || v == "0" {
				w.say("Ще немає даних для перевірки " + name)
				healthy = false
			}
		}
	}
	for _, feature := range []string{"rum", "profiles"} {
		if !w.feature(feature) {
			continue
		}
		p := c[feature+"_port"]
		if _, err := local(p, "/healthz"); err != nil {
			healthy = false
			w.say(feature + " gateway: недоступний")
			continue
		}
		w.say(feature + " gateway: HTTP 200")
		if feature == "profiles" {
			b, err := local(p, "/metrics")
			if err != nil {
				w.say("profiles gateway: метрики недоступні")
				healthy = false
				continue
			}
			for _, name := range []string{"profile_gateway_queue_profiles", "profile_gateway_queue_oldest_age_seconds"} {
				values := samples(b, name)
				if len(values) == 0 {
					healthy = false
				}
				w.say(name + ": " + sumText(values))
			}
		}
	}
	return healthy
}

package delivery

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"
)

type manifest struct {
	Project, Environment, Node string
	Features                   []string
	Provider                   *string  `json:"tracing_provider"`
	Sources                    []string `json:"metric_sources"`
}

func readManifest(path string) (manifest, error) {
	var m manifest
	data, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	if err = json.Unmarshal(data, &m); err != nil {
		return m, err
	}
	if !regexp.MustCompile("^[a-z][a-z0-9-]{1,47}$").MatchString(m.Project) || !regexp.MustCompile("^[a-zA-Z0-9_.-]+$").MatchString(m.Environment) || m.Features == nil {
		return m, errors.New("invalid deployment manifest")
	}
	tracing := slices.Contains(m.Features, "otel") || slices.Contains(m.Features, "traces")
	for _, f := range m.Features {
		if !slices.Contains([]string{"otel", "traces", "rum", "profiles", "infrastructure", "releases"}, f) {
			return m, errors.New("unknown feature")
		}
	}
	provider := "none"
	if tracing {
		provider = "otel"
	}
	if m.Provider == nil {
		m.Provider = &provider
	} else if *m.Provider != provider {
		return m, errors.New("invalid provider")
	}
	if !validSources(m.Sources) {
		return m, errors.New("invalid metric sources")
	}
	return m, nil
}

type checker struct {
	manifest
	client                     client
	now, start                 int64
	window, logsFilter, labels string
	cache                      map[string][]sample
}

func quote(s string) string { data, _ := json.Marshal(s); return string(data) }
func stamp(n int64) string  { return time.Unix(n, 0).UTC().Format(time.RFC3339) }
func number(v any) (float64, error) {
	n, err := strconv.ParseFloat(fmt.Sprint(v), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, shape
	}
	return n, nil
}
func newChecker(m manifest, c client, minutes int) *checker {
	now := time.Now().Unix()
	start := now - int64(minutes)*60
	labels := "project=" + quote(m.Project) + ",environment=" + quote(m.Environment)
	if m.Node != "" {
		labels += ",agent_node=" + quote(m.Node)
	}
	filter := "project:" + quote(m.Project) + ` "deployment.environment.name":` + quote(m.Environment) + " _time:[" + stamp(start) + ", " + stamp(now) + "]"
	return &checker{m, c, now, start, fmt.Sprintf("[%dm]", minutes), filter, labels, map[string][]sample{}}
}

type result struct {
	Signal  string `json:"signal"`
	Status  string `json:"status"`
	Details object `json:"details,omitempty"`
	Hint    string `json:"hint"`
}
type action func() (string, object, error)

func status(ok bool) string {
	if ok {
		return "observed"
	}
	return "missing"
}
func (c *checker) report() (object, []result, string) {
	checks := []result{}
	overall := "observed"
	run := func(name string, enabled bool, fn action, hint string) {
		item := result{Signal: name, Hint: hint}
		if !enabled {
			item.Status = "skipped"
			item.Hint = "Не обрано у цьому bundle."
		} else {
			var err error
			item.Status, item.Details, err = fn()
			if err != nil {
				item.Status = "error"
				item.Details = nil
				item.Hint = err.Error()
				overall = "error"
			} else if item.Status == "missing" && overall != "error" {
				overall = "incomplete"
			}
		}
		checks = append(checks, item)
	}
	has := func(s string) bool { return slices.Contains(c.Features, s) }
	tracing := has("traces") || has("otel")
	run("metrics", true, c.scrape, "Звірте vmagent targets, remote-write та project/environment labels.")
	run("service_probes", has("infrastructure"), c.coverage, "Звірте mysql_up з паролем exporter, FPM pool/status та фактичну адресу Varnish; active service недостатньо.")
	run("traces", tracing, c.traces, "Зробіть новий PHP-запит: cache HIT не запускає Magento. Перевірте sampling, worker runtime і Collector.")
	run("request_metrics", tracing, func() (string, object, error) { return c.application(false) }, "Перевірте spanmetrics і request mapping; робочий exporter не доводить наявність метрик Magento.")
	run("logs", true, c.logs, "Потрібен новий Magento log у цьому вікні; перевірте шлях, права filelog та доставку.")
	run("rum", has("rum"), c.rum, "Відкрийте сторінку зі згодою, взаємодійте й приховайте вкладку; перевірте beacon 202, sampling і URL payload.")
	run("rum_metrics", has("rum"), func() (string, object, error) { return c.application(true) }, "Перевірте OTLP metrics pipeline: browser logs і Web Vitals histograms доставляються окремо.")
	run("profiles", has("profiles"), c.profiles, "Потрібен новий sampled PHP CPU profile; перевірте Excimer, профілювання у FPM та profile gateway.")
	report := object{"project": c.Project, "environment": c.Environment, "start": stamp(c.start), "end": stamp(c.now), "expected_provider": *c.Provider, "expected_features": c.Features, "scope": "recent_delivery_only", "read_only": true, "checks": checks, "status": overall, "limitation": "Це перевірка свіжих даних у tenant, не повне приймання Magento, усіх nodes, trace coverage, UI чи overhead. Стан signals_verified не змінюється."}
	return report, checks, overall
}

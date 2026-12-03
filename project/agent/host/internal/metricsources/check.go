package metricsources

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/nginx"
)

type Result struct {
	Source   string   `json:"source"`
	OK       *bool    `json:"ok"`
	Detail   string   `json:"detail"`
	Series   int      `json:"queue_series,omitempty"`
	Messages *float64 `json:"queued_messages,omitempty"`
}

func Fetch(url string, timeout time.Duration, limit int64) ([]byte, int, error) {
	tr := &http.Transport{DisableKeepAlives: true, Proxy: nil}
	defer tr.CloseIdleConnections()
	client := http.Client{Timeout: timeout, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := client.Get(url)
	if err != nil {
		return nil, 0, err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, limit))
	return b, r.StatusCode, err
}

var nodeSample = regexp.MustCompile(`(?m)^node_exporter_build_info\{[^\n]*\}\s+1(?:\.0)?\s*$`)
var queueSample = regexp.MustCompile(`(?m)^rabbitmq_(?:detailed_)?queue_messages(?:\{[^\n]*\})?\s+([\d.eE+-]+)(?:\s|$)`)

func probe(source, url string) Result {
	ok := false
	r := Result{Source: source, OK: &ok}
	b, status, err := Fetch(url, 3*time.Second, 4<<20)
	switch {
	case err != nil || !utf8.Valid(b):
		r.Detail = "Endpoint недоступний; перевірте адресу/listener"
		if source == "rabbitmq" {
			r.Detail += " і rabbitmq_prometheus"
		}
	case status < 200 || status > 299:
		r.Detail = fmt.Sprintf("HTTP %d; перевірте приватний metrics endpoint і правила доступу", status)
	case source == "nginx":
		m := nginx.StubStatus.FindSubmatch(b)
		ok = m != nil
		r.Detail = "HTTP 200 без коректного stub_status; перевірте URL/location"
		if ok {
			r.Detail = "stub_status доступний; requests=" + string(m[4]) + " (весь Nginx instance)"
		}
	case source == "node":
		ok = nodeSample.Match(b)
		r.Detail = "HTTP 200 без node_exporter_build_info; перевірте endpoint"
		if ok {
			r.Detail = "node_exporter /metrics доступний (existing)"
		}
	default:
		matches := queueSample.FindAllSubmatch(b, -1)
		sum := 0.0
		for _, m := range matches {
			v, err := strconv.ParseFloat(string(m[1]), 64)
			if err != nil {
				r.Detail = "Invalid RabbitMQ sample"
				return r
			}
			sum += v
		}
		if len(matches) > 0 {
			ok = true
			r.Detail = "Prometheus queue metrics доступні"
			r.Series = len(matches)
			r.Messages = &sum
		} else if s := strings.TrimSpace(string(b)); s == "" || strings.HasPrefix(s, "#") {
			r.OK = nil
			r.Detail = "Endpoint відповів; queue samples відсутні. Перевірте наявність черг і вибраний metrics path; це не доказ зупинки RabbitMQ."
		} else {
			r.Detail = "Відповідь не містить очікуваних RabbitMQ queue metrics; перевірте metrics path"
		}
	}
	return r
}
func RabbitCheck(c hostconfig.Settings) Result {
	path := c["rabbitmq_metrics_path"]
	if path == "" {
		path = "/metrics"
	}
	if path == "/metrics/detailed" {
		path += "?family=queue_coarse_metrics"
	}
	return probe("rabbitmq", "http://"+c["address_rabbitmq"]+path)
}
func Checks(c hostconfig.Settings) []Result {
	r := []Result{}
	if c["metric_rabbitmq"] == "yes" {
		r = append(r, RabbitCheck(c))
	}
	if c["metric_nginx"] == "yes" {
		r = append(r, probe("nginx", nginx.Endpoint(c)))
	}
	if c["metric_node"] == "yes" && c["node_mode"] == "existing" {
		r = append(r, probe("node", "http://"+NodeAddress(c)+"/metrics"))
	}
	return r
}
func (r Result) Require() error {
	if r.OK != nil && !*r.OK {
		return errors.New(r.Detail)
	}
	return nil
}

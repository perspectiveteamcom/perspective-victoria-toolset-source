package delivery

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

func (c *checker) traces() (string, object, error) {
	service := c.Project + "-magento"
	var response struct {
		Errors []any
		Data   []struct {
			TraceID string
			Spans   []struct {
				StartTime *int64
				ProcessID string
			}
			Processes map[string]struct{ ServiceName string }
		}
	}
	q := url.Values{"service": {service}, "start": {fmt.Sprint(c.start * 1e6)}, "end": {fmt.Sprint(c.now * 1e6)}, "limit": {"5"}, "tags": {`{"resource_attr:project":` + quote(c.Project) + `,"resource_attr:deployment.environment.name":` + quote(c.Environment) + "}"}}
	if err := c.client.get("/traces/select/jaeger/api/traces", q, nil, &response); err != nil {
		return "", nil, err
	}
	if len(response.Errors) > 0 {
		return "", nil, errors.New("Trace API повернув помилку запиту; перевірте сумісність Jaeger API.")
	}
	if response.Data == nil {
		return "", nil, shape
	}
	seen := map[string]bool{}
	spans := 0
	for _, t := range response.Data {
		if t.Spans == nil {
			return "", nil, shape
		}
		for _, s := range t.Spans {
			if s.StartTime == nil {
				return "", nil, shape
			}
			if *s.StartTime < c.start*1e6 || *s.StartTime > c.now*1e6 {
				continue
			}
			process, ok := t.Processes[s.ProcessID]
			if !ok {
				return "", nil, shape
			}
			if process.ServiceName == service {
				if t.TraceID == "" {
					return "", nil, shape
				}
				seen[t.TraceID] = true
				spans++
			}
		}
	}
	return status(len(seen) > 0), object{"sampled_traces": len(seen), "matching_spans": spans, "search_limit": 5, "meaning": "Обмежена вибірка; не загальна кількість traces або перевірка всіх parents."}, nil
}
func count(row object, key string) (int64, error) {
	n, err := strconv.ParseInt(fmt.Sprint(row[key]), 10, 64)
	if err != nil {
		return 0, shape
	}
	return n, nil
}
func (c *checker) logs() (string, object, error) {
	rows, err := c.client.logs(c.logsFilter + ` "service.name":` + quote(c.Project+"-magento") + " | stats count() as records")
	if err != nil {
		return "", nil, err
	}
	var total int64
	for _, row := range rows {
		n, err := count(row, "records")
		if err != nil {
			return "", nil, err
		}
		total += n
	}
	return status(total > 0), object{"records": total}, nil
}
func (c *checker) rum() (string, object, error) {
	rows, err := c.client.logs(c.logsFilter + ` "service.name":` + quote(c.Project+"-browser") + ` "url.path":~"^/" | stats by ("event.name", "browser.metric.name") count() as records, count_uniq("url.path") as paths`)
	if err != nil {
		return "", nil, err
	}
	vitals := map[string]int64{"LCP": 0, "INP": 0, "CLS": 0, "FCP": 0, "TTFB": 0}
	withURL := []string{}
	var pages, failures int64
	for _, row := range rows {
		n, err := count(row, "records")
		if err != nil {
			return "", nil, err
		}
		switch row["event.name"] {
		case "browser.page_view":
			pages += n
		case "browser.error":
			failures += n
		case "browser.web_vital":
			name, _ := row["browser.metric.name"].(string)
			if _, ok := vitals[name]; !ok {
				continue
			}
			vitals[name] += n
			paths, err := count(row, "paths")
			if err != nil {
				return "", nil, err
			}
			if paths > 0 && !slices.Contains(withURL, name) {
				withURL = append(withURL, name)
			}
		}
	}
	ok := pages > 0 && len(withURL) == len(vitals)
	for _, n := range vitals {
		ok = ok && n != 0
	}
	slices.Sort(withURL)
	return status(ok), object{"page_records": pages, "vital_records": vitals, "vitals_with_url": withURL, "error_records": failures, "meaning": "Нуль browser errors не доводить збій: контрольовану помилку перевіряйте окремо."}, nil
}
func (c *checker) profiles() (string, object, error) {
	const base = "/profiles/querier.v1.QuerierService/"
	timerange := object{"start": c.start * 1000, "end": c.now * 1000}
	var types struct {
		ProfileTypes []struct{ SampleType, SampleUnit, ID string }
	}
	if err := c.client.get(base+"ProfileTypes", nil, timerange, &types); err != nil {
		return "", nil, err
	}
	total := float64(0)
	for _, kind := range types.ProfileTypes {
		if kind.SampleType != "cpu" || kind.SampleUnit != "nanoseconds" {
			continue
		}
		if kind.ID == "" {
			return "", nil, shape
		}
		timerange["profileTypeID"] = kind.ID
		timerange["labelSelector"] = "{project=" + quote(c.Project) + ",environment=" + quote(c.Environment) + ",service_name=" + quote(c.Project+"-magento") + "}"
		timerange["maxNodes"] = 1
		var r struct{ Flamegraph struct{ Total any } }
		if err := c.client.get(base+"SelectMergeStacktraces", nil, timerange, &r); err != nil {
			return "", nil, err
		}
		if r.Flamegraph.Total != nil {
			n, err := number(r.Flamegraph.Total)
			if err != nil || n < 0 {
				return "", nil, shape
			}
			total += n
		}
	}
	return status(total > 0), object{"cpu_nanoseconds": total}, nil
}
func (c *checker) application(browser bool) (string, object, error) {
	names := []string{"magento_http_server_duration_seconds_count"}
	labels := "project=" + quote(c.Project) + ",deployment_environment_name=" + quote(c.Environment)
	if browser {
		names = []string{"browser_cls_count", "browser_fcp_seconds_count", "browser_inp_seconds_count", "browser_lcp_seconds_count", "browser_ttfb_seconds_count"}
		labels += ",service_name=" + quote(c.Project+"-browser")
	}
	rows, err := c.client.metrics("last_over_time({__name__=~"+quote(strings.Join(names, "|"))+","+labels+"}"+c.window+")", c.now)
	if err != nil {
		return "", nil, err
	}
	counts := map[string]float64{}
	for _, name := range names {
		counts[name] = 0
	}
	for _, r := range rows {
		n, err := number(r.Value[1])
		if err != nil || n < 0 {
			return "", nil, shape
		}
		key := r.Metric["__name__"]
		if _, ok := counts[key]; !ok {
			return "", nil, shape
		}
		counts[key] += n
	}
	ok := true
	for _, n := range counts {
		ok = ok && n != 0
	}
	return status(ok), object{"cumulative_counts": counts, "meaning": "Свіжі samples histogram counters; це не кількість нових запитів у часовому вікні."}, nil
}

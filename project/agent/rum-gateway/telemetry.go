package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type object = map[string]any

var invalid = errors.New("invalid browser payload")

func attr(key string, value any) object {
	kind := "stringValue"
	switch value.(type) {
	case bool:
		kind = "boolValue"
	case float64, int64, json.Number:
		kind = "doubleValue"
	}
	return object{"key": key, "value": object{kind: value}}
}

type batch struct {
	resource                         object
	labels, context, records, points []object
	start, now                       string
}

func newBatch(page, service string) *batch {
	now := time.Now().UnixNano()
	labels := []object{attr("browser.page.type", page)}
	return &batch{resource: object{"attributes": []object{attr("service.name", service)}}, labels: labels, context: slices.Clone(labels), records: []object{}, points: []object{}, start: strconv.FormatInt(now-1, 10), now: strconv.FormatInt(now, 10)}
}
func (b *batch) log(name, text string, severity int, attrs ...object) {
	labels := append(slices.Clone(b.context), attr("event.name", name))
	b.records = append(b.records, object{"timeUnixNano": b.now, "severityNumber": severity, "body": object{"stringValue": text}, "attributes": append(labels, attrs...)})
}
func (b *batch) point(labels []object) object {
	return object{"attributes": labels, "startTimeUnixNano": b.start, "timeUnixNano": b.now}
}
func (b *batch) count(name string, counts []object) {
	b.points = append(b.points, object{"name": name, "sum": object{"aggregationTemporality": 1, "isMonotonic": true, "dataPoints": counts}})
}
func (b *batch) pageView() {
	b.log("browser.page_view", "Browser page view", 9)
	p := b.point(b.labels)
	p["asInt"] = "1"
	b.count("browser.page_views", []object{p})
}

func (b *batch) vital(name string, raw json.Number) error {
	value, err := raw.Float64()
	if err != nil {
		return invalid
	}
	bound := 600000.
	unit := "ms"
	suffix := " ms"
	if name == "CLS" {
		bound = 10
		unit = "1"
		suffix = ""
	}
	if value < 0 || value > bound {
		return invalid
	}
	display := string(raw)
	if strings.ContainsAny(display, ".eE") {
		display = strconv.FormatFloat(value, 'g', -1, 64)
		if !strings.ContainsAny(display, ".e") {
			display += ".0"
		}
	}
	b.log("browser.web_vital", "Browser "+name+": "+display+suffix, 9, attr("browser.metric.name", name), attr("browser.metric.value", raw), attr("browser.metric.unit", unit))
	bounds := []float64{0, 0.05, 0.1, 0.25, 0.5, 1, 2, 5}
	if name != "CLS" {
		value /= 1000
		unit = "s"
		bounds = []float64{0.05, 0.1, 0.2, 0.5, 1, 1.8, 2.5, 4, 8, 15, 30, 60}
	}
	buckets := make([]string, len(bounds)+1)
	for i := range buckets {
		buckets[i] = "0"
	}
	buckets[sort.SearchFloat64s(bounds, value)] = "1"
	p := b.point(b.labels)
	p["sum"] = value
	p["count"] = "1"
	p["explicitBounds"] = bounds
	p["bucketCounts"] = buckets
	b.points = append(b.points, object{"name": "browser." + strings.ToLower(name), "unit": unit, "histogram": object{"aggregationTemporality": 1, "dataPoints": []object{p}}})
	return nil
}
func (b *batch) payload(kind string) object {
	scope := object{"name": "company.browser"}
	if kind == "metrics" {
		return object{"resourceMetrics": []object{{"resource": b.resource, "scopeMetrics": []object{{"scope": scope, "metrics": b.points}}}}}
	}
	return object{"resourceLogs": []object{{"resource": b.resource, "scopeLogs": []object{{"scope": scope, "logRecords": b.records}}}}}
}
func (b *batch) browserError(raw any, v2 bool) (string, error) {
	if !v2 {
		typ, _ := raw.(string)
		if !allowed(typ, "TypeError ReferenceError SyntaxError RangeError URIError EvalError Error") {
			return "", invalid
		}
		b.log("browser.error", "Browser "+typ, 17, attr("browser.error.type", typ))
		return typ, nil
	}
	e, ok := raw.(object)
	if !ok || !hasKeys(e, "kind type message source line column") {
		return "", invalid
	}
	kind, _ := e["kind"].(string)
	typ, _ := e["type"].(string)
	if !allowed(kind, "runtime unhandledrejection console resource csp") || !allowed(typ, "TypeError ReferenceError SyntaxError RangeError URIError EvalError Error") {
		return "", invalid
	}
	message, ok := e["message"].(string)
	source, ok2 := e["source"].(string)
	if !ok || !ok2 || len(message) > 256 || len(source) > 256 {
		return "", invalid
	}
	detail := safeMessage(message)
	summary := detail
	if summary == "" {
		summary = typ
	}
	attrs := []object{attr("browser.error.type", typ), attr("browser.error.kind", kind), attr("browser.error.message", detail), attr("browser.error.source", sourceURL(source))}
	for _, key := range []string{"line", "column"} {
		n, ok := e[key].(json.Number)
		if !ok {
			return "", invalid
		}
		v, err := n.Int64()
		if err != nil || v < 0 || v > 10000000 {
			return "", invalid
		}
		attrs = append(attrs, attr("browser.error."+key, v))
	}
	b.log("browser.error", fmt.Sprintf("Browser %s: %s", kind, summary), 17, attrs...)
	return typ, nil
}

package main

import (
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var viewID = regexp.MustCompile("^[a-f0-9]{32}$")

func hasKeys(o object, fields string) bool {
	keys := strings.Fields(fields)
	if len(o) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := o[k]; !ok {
			return false
		}
	}
	return true
}
func allowed(s, values string) bool { return slices.Contains(strings.Fields(values), s) }
func parse(r io.Reader, service string) (*batch, error) {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	var doc object
	if err := dec.Decode(&doc); err != nil {
		return nil, invalid
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return nil, invalid
	}
	version, present := doc["version"]
	fields := "page metrics errors"
	if present {
		if version != json.Number("2") {
			return nil, invalid
		}
		fields += " version path view pageView"
	}
	if !hasKeys(doc, fields) {
		return nil, invalid
	}
	page, _ := doc["page"].(string)
	metrics, ok := doc["metrics"].([]any)
	errs, ok2 := doc["errors"].([]any)
	if !allowed(page, "home content product category search cart checkout login other") || !ok || !ok2 || len(metrics) > 5 || len(errs) > 10 {
		return nil, invalid
	}
	b := newBatch(page, service)
	if present {
		path, _ := doc["path"].(string)
		view, _ := doc["view"].(string)
		pageView, ok := doc["pageView"].(bool)
		if len(path) > 512 || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || !viewID.MatchString(view) || !ok {
			return nil, invalid
		}
		b.context = append(b.context, attr("url.path", pagePath(path)), attr("browser.view.id", view))
		if pageView {
			b.pageView()
		}
	}
	seen := map[string]bool{}
	for _, raw := range metrics {
		m, ok := raw.(object)
		if !ok || !hasKeys(m, "name value") {
			return nil, invalid
		}
		name, _ := m["name"].(string)
		value, ok := m["value"].(json.Number)
		if !ok || seen[name] || !allowed(name, "LCP CLS FCP INP TTFB") {
			return nil, invalid
		}
		seen[name] = true
		if err := b.vital(name, value); err != nil {
			return nil, err
		}
	}
	names := []string{}
	counts := map[string]int{}
	for _, raw := range errs {
		typ, err := b.browserError(raw, present)
		if err != nil {
			return nil, err
		}
		if counts[typ] == 0 {
			names = append(names, typ)
		}
		counts[typ]++
	}
	if len(counts) > 0 {
		points := []object{}
		for _, typ := range names {
			p := b.point(append(slices.Clone(b.labels), attr("browser.error.type", typ)))
			p["asInt"] = strconv.Itoa(counts[typ])
			points = append(points, p)
		}
		b.count("browser.errors", points)
	}
	return b, nil
}

package delivery

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

type source struct {
	name, job string
	metrics   []string
}

var definitions = []source{
	{"node", "node", []string{"node_cpu_seconds_total", "node_memory_MemAvailable_bytes", "node_filesystem_avail_bytes"}},
	{"mysql", "mysql", []string{"mysql_up"}}, {"redis", "redis", []string{"redis_up"}}, {"fpm", "php-fpm", []string{"phpfpm_up"}},
	{"opensearch", "opensearch", []string{"elasticsearch_clusterinfo_up"}}, {"varnish", "varnish", []string{"probe_success"}},
	{"rabbitmq", "rabbitmq", []string{"rabbitmq_queue_messages"}}, {"nginx", "", []string{"nginx_requests_total"}},
}

func validSources(names []string) bool {
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] || !slices.ContainsFunc(definitions, func(s source) bool { return s.name == name }) {
			return false
		}
		seen[name] = true
	}
	return true
}

type sample struct {
	labels    map[string]string
	value, at float64
}

func (c *checker) samples(selector string) ([]sample, error) {
	if rows, ok := c.cache[selector]; ok {
		return rows, nil
	}
	query := selector + c.window + ") keep_metric_names"
	values, err := c.client.metrics("last_over_time("+query, c.now)
	if err != nil {
		return nil, err
	}
	times, err := c.client.metrics("tlast_over_time("+query, c.now)
	if err != nil {
		return nil, err
	}
	timestamps := map[string]float64{}
	for _, r := range times {
		key, _ := json.Marshal(r.Metric)
		n, err := number(r.Value[1])
		if err != nil {
			return nil, err
		}
		timestamps[string(key)] = n
	}
	var rows []sample
	for _, r := range values {
		key, _ := json.Marshal(r.Metric)
		t, ok := timestamps[string(key)]
		if !ok {
			continue
		}
		n, err := number(r.Value[1])
		if err != nil {
			return nil, err
		}
		rows = append(rows, sample{r.Metric, n, t})
	}
	c.cache[selector] = rows
	return rows, nil
}
func newest(rows []sample) []sample {
	if len(rows) == 0 {
		return nil
	}
	t := rows[0].at
	for _, r := range rows {
		t = max(t, r.at)
	}
	var result []sample
	for _, r := range rows {
		if r.at == t {
			result = append(result, r)
		}
	}
	return result
}

type selection struct {
	Sources []string `json:"sources"`
	At      float64  `json:"sampled_at"`
}

func inventory(up []sample) (map[string]selection, error) {
	groups := map[string][]sample{}
	for _, r := range up {
		if r.labels["job"] == "vmagent" {
			n := r.labels["agent_node"]
			groups[n] = append(groups[n], r)
		}
	}
	inv := map[string]selection{}
	for node, rows := range groups {
		latest := newest(rows)
		schema := latest[0].labels["observability_sources_schema"]
		value := latest[0].labels["observability_sources"]
		for _, r := range latest {
			if r.labels["observability_sources_schema"] != schema || r.labels["observability_sources"] != value {
				return nil, errors.New("Суперечливі списки джерел одного node; перевірте унікальність agent_node.")
			}
		}
		if schema == "" {
			continue
		}
		if schema != "1" {
			return nil, errors.New("Непідтримувана схема inventory джерел; оновіть central checker.")
		}
		sources := []string{}
		if value != "none" {
			sources = strings.Split(value, ",")
		}
		if node == "" || !validSources(sources) {
			return nil, errors.New("Некоректний inventory джерел; перевірте налаштування project agent.")
		}
		slices.Sort(sources)
		inv[node] = selection{sources, latest[0].at}
	}
	return inv, nil
}
func (c *checker) scrape() (string, object, error) {
	up, err := c.samples("up{" + c.labels + "}")
	if err != nil {
		return "", nil, err
	}
	inv, err := inventory(up)
	if err != nil {
		return "", nil, err
	}
	groups := map[[3]string][]sample{}
	var keys [][3]string
	for _, r := range up {
		node, job := r.labels["agent_node"], r.labels["job"]
		if job == "" {
			job = "?"
		}
		name := r.labels["observability_managed_source"]
		managed := slices.ContainsFunc(definitions, func(s source) bool { return s.name == name && s.job == job })
		if selected, ok := inv[node]; ok && managed && !slices.Contains(selected.Sources, name) {
			continue
		}
		target := r.labels["instance"]
		if managed || slices.Contains([]string{"vmagent", "collector", "profile-gateway"}, job) {
			target = ""
		}
		key := [3]string{node, job, target}
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], r)
	}
	states := []object{}
	ok := len(keys) > 0
	for _, key := range keys {
		for _, r := range newest(groups[key]) {
			ok = ok && r.value == 1
			states = append(states, object{"node": key[0], "job": key[1], "value": r.value, "sampled_at": r.at})
		}
	}
	return status(ok), object{"targets": states, "meaning": "Останні scrape samples; доступ exporter до служби та повнота обраних джерел перевіряються окремо."}, nil
}

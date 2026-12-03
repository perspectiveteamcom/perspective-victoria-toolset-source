package delivery

import (
	"slices"
	"strings"
)

func (c *checker) coverage() (string, object, error) {
	up, err := c.samples("up{" + c.labels + "}")
	if err != nil {
		return "", nil, err
	}
	inv, err := inventory(up)
	if err != nil {
		return "", nil, err
	}
	checks := []object{}
	if len(inv) == 0 {
		return "missing", object{"inventory": "missing", "sources": checks, "meaning": "Немає свіжого списку джерел від project agent. Повторіть підготовку оновленим майстром; наявні up не доводять повноту."}, nil
	}
	var names []string
	for _, s := range definitions {
		if s.job != "" {
			names = append(names, s.metrics...)
		}
	}
	slices.Sort(names)
	rows, err := c.samples("{__name__=~" + quote(strings.Join(names, "|")) + "," + c.labels + "}")
	if err != nil {
		return "", nil, err
	}
	nodes := []string{}
	for n := range inv {
		nodes = append(nodes, n)
	}
	slices.Sort(nodes)
	expected := slices.Clone(c.Sources)
	slices.Sort(expected)
	state := "skipped"
	for _, node := range nodes {
		selected := inv[node].Sources
		if c.Sources != nil && !slices.Equal(expected, selected) {
			return "missing", object{"inventory": inv, "sources": []object{}, "meaning": "Список джерел на node відрізняється від наданого deployment.json; звірте актуальний manifest."}, nil
		}
		for _, s := range definitions {
			item := object{"node": node, "source": s.name, "status": "skipped"}
			checks = append(checks, item)
			if !slices.Contains(selected, s.name) {
				continue
			}
			if err = c.probe(item, node, s, up, rows); err != nil {
				return "", nil, err
			}
			if item["status"] == "missing" {
				state = "missing"
			} else if state == "skipped" {
				state = "observed"
			}
		}
	}
	return state, object{"inventory": inv, "sources": checks, "meaning": "Джерела з останнього inventory кожного node; Varnish перевіряє TCP target, RabbitMQ без queue samples лише metrics endpoint. Custom jobs перевіряються через up."}, nil
}
func forJob(rows []sample, node, job string) []sample {
	var out []sample
	for _, r := range rows {
		if r.labels["agent_node"] == node && r.labels["job"] == job {
			out = append(out, r)
		}
	}
	return out
}
func (c *checker) probe(item object, node string, s source, up, rows []sample) error {
	item["status"] = "missing"
	var relevant []sample
	if s.job != "" {
		health := newest(forJob(up, node, s.job))
		if len(health) == 0 || slices.ContainsFunc(health, func(r sample) bool { return r.value != 1 }) {
			item["reason"] = "scrape_missing_or_failed"
			return nil
		}
		relevant = forJob(rows, node, s.job)
	} else {
		var err error
		labels := "project=" + quote(c.Project) + ",deployment_environment_name=" + quote(c.Environment) + ",service_instance_id=" + quote(node) + ",service_name=" + quote(c.Project+"-nginx")
		relevant, err = c.samples("nginx_requests_total{" + labels + "}")
		if err != nil {
			return err
		}
	}
	sizes := map[string]int{}
	healthy, missing := true, false
	for _, name := range s.metrics {
		var matches []sample
		for _, r := range relevant {
			if r.labels["__name__"] == name {
				matches = append(matches, r)
			}
		}
		found := newest(matches)
		sizes[name] = len(found)
		missing = missing || len(found) == 0
		for _, r := range found {
			if slices.Contains([]string{"mysql", "redis", "fpm", "opensearch", "varnish"}, s.name) {
				healthy = healthy && r.value == 1
			} else {
				healthy = healthy && r.value >= 0
			}
		}
	}
	item["metric_series"] = sizes
	switch {
	case missing && s.name == "rabbitmq":
		item["status"] = "observed"
		item["reason"] = "metrics_endpoint_scraped_no_queue_samples"
		item["meaning"] = "Endpoint доступний. Черги можуть бути відсутні; кількість messages цим результатом не підтверджена."
	case missing:
		item["reason"] = "source_metrics_missing"
	case healthy:
		item["status"] = "observed"
		item["reason"] = "source_metrics_observed"
	default:
		item["reason"] = "source_probe_failed"
	}
	return nil
}

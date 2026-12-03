package metricsources

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"victoria/observability-agent/internal/hostconfig"
)

type obj = map[string]any
type jobs []obj

func source(name string) string {
	if name == "php-fpm" {
		return "fpm"
	}
	return name
}
func targets(job obj) ([]obj, error) {
	rows, ok := job["static_configs"].([]any)
	if !ok {
		return nil, errors.New("invalid static_configs")
	}
	out := []obj{}
	for _, row := range rows {
		v, ok := row.(map[string]any)
		if !ok {
			return nil, errors.New("invalid scrape target")
		}
		out = append(out, v)
	}
	return out, nil
}
func generated(c hostconfig.Settings) jobs {
	result := jobs{}
	add := func(name, address string, opts obj) {
		if c["metric_"+source(name)] != "yes" {
			return
		}
		if opts == nil {
			opts = obj{}
		}
		opts["job_name"] = name
		opts["static_configs"] = []any{obj{"targets": []any{address}, "labels": obj{"observability_managed_source": source(name)}}}
		result = append(result, opts)
	}
	add("node", NodeAddress(c), nil)
	for _, x := range []struct {
		name string
		port int
	}{{"redis", 9121}, {"mysql", 9104}, {"php-fpm", 9253}, {"opensearch", 9114}} {
		add(x.name, fmt.Sprintf("127.0.0.1:%d", x.port), obj{"scrape_interval": "10s"})
	}
	path := c["rabbitmq_metrics_path"]
	opt := obj{}
	if path != "" && path != "/metrics" {
		opt["metrics_path"] = path
	}
	if path == "/metrics/detailed" {
		opt["params"] = obj{"family": []any{"queue_coarse_metrics"}}
		opt["metric_relabel_configs"] = []any{obj{"source_labels": []any{"__name__"}, "regex": "rabbitmq_detailed_(queue_messages(?:_ready|_unacked)?)", "target_label": "__name__", "replacement": "rabbitmq_${1}"}}
	}
	add("rabbitmq", c["address_rabbitmq"], opt)
	add("varnish", c["address_varnish"], obj{"scrape_interval": "10s", "metrics_path": "/probe", "params": obj{"module": []any{"tcp_connect"}}, "relabel_configs": []any{obj{"source_labels": []any{"__address__"}, "target_label": "__param_target"}, obj{"source_labels": []any{"__param_target"}, "target_label": "instance"}, obj{"target_label": "__address__", "replacement": "127.0.0.1:9115"}}})
	return result
}
func equivalent(a, b obj) bool {
	normal := func(j obj) obj {
		if j == nil {
			return nil
		}
		out := maps.Clone(j)
		name, _ := j["job_name"].(string)
		rows, err := targets(j)
		if err != nil {
			return out
		}
		converted := []any{}
		for _, row := range rows {
			v := maps.Clone(row)
			labels, _ := row["labels"].(map[string]any)
			if labels["observability_managed_source"] == source(name) {
				v["labels"] = maps.Clone(labels)
				l := v["labels"].(map[string]any)
				delete(l, "observability_managed_source")
				if len(l) == 0 {
					delete(v, "labels")
				}
			}
			converted = append(converted, v)
		}
		out["static_configs"] = converted
		return out
	}
	return reflect.DeepEqual(normal(a), normal(b))
}
func readJobs(dir, file, field string) (jobs, error) {
	var d map[string]json.RawMessage
	if err := hostconfig.Read(filepath.Join(dir, file), &d); err != nil {
		return nil, err
	}
	var j jobs
	if err := json.Unmarshal(d[field], &j); err != nil {
		return nil, err
	}
	return j, nil
}

type indexed struct {
	order  []string
	byName map[string]obj
}

func (j *indexed) put(row obj) error {
	name, ok := row["job_name"].(string)
	if !ok || name == "" {
		return errors.New("missing scrape job name")
	}
	if j.byName[name] == nil {
		j.order = append(j.order, name)
	}
	j.byName[name] = row
	return nil
}
func index(rows jobs) (*indexed, error) {
	i := &indexed{byName: map[string]obj{}}
	for _, row := range rows {
		if err := i.put(row); err != nil {
			return nil, err
		}
	}
	return i, nil
}
func reconcile(c, previous hostconfig.Settings, dir string, selected jobs) (*indexed, error) {
	active := dir
	if v := previous["agent_root"]; v != "" {
		active = v
	}
	if len(previous) > 0 && previous["project"] != c["project"] {
		return nil, errors.New("metric settings belong to another project")
	}
	own, err := readJobs(active, "managed-metrics.json", "scrape_jobs")
	legacy := os.IsNotExist(err)
	if err != nil {
		if !legacy {
			return nil, err
		}
		own = generated(previous)
	}
	matchesOwned := func(live, expected obj) bool {
		if equivalent(live, expected) {
			return true
		}
		if legacy && expected["scrape_interval"] != nil && live["scrape_interval"] == nil {
			before := maps.Clone(expected)
			delete(before, "scrape_interval")
			return equivalent(live, before)
		}
		return false
	}
	owned, err := index(own)
	if err != nil {
		return nil, err
	}
	want, err := index(selected)
	if err != nil {
		return nil, err
	}
	base, err := readJobs(dir, "scrape.yml", "scrape_configs")
	if err != nil {
		return nil, err
	}
	existing, err := index(base)
	if err != nil {
		return nil, err
	}
	if len(previous) > 0 && active != dir {
		prior, err := readJobs(active, "scrape.yml", "scrape_configs")
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		for _, job := range prior {
			name, _ := job["job_name"].(string)
			if slices.Contains([]string{"collector", "vmagent", "profile-gateway"}, name) {
				continue
			}
			if owned.byName[name] != nil {
				if !matchesOwned(job, owned.byName[name]) && !equivalent(job, want.byName[name]) {
					return nil, errors.New("Managed scrape job changed outside the wizard: " + name)
				}
				continue
			}
			if existing.byName[name] != nil && !reflect.DeepEqual(existing.byName[name], job) {
				return nil, errors.New("Bundle conflicts with custom scrape job: " + name)
			}
			if err := existing.put(job); err != nil {
				return nil, err
			}
		}
	}
	for name, job := range owned.byName {
		if live := existing.byName[name]; live != nil {
			if !matchesOwned(live, job) && !equivalent(live, want.byName[name]) {
				return nil, errors.New("Managed scrape job changed outside the wizard: " + name)
			}
			delete(existing.byName, name)
		}
	}
	existing.order = slices.DeleteFunc(existing.order, func(name string) bool { return existing.byName[name] == nil })
	for _, job := range selected {
		name := job["job_name"].(string)
		if prior := existing.byName[name]; prior != nil && !equivalent(prior, job) {
			return nil, errors.New("Selected source conflicts with custom scrape job: " + name)
		}
		if err := existing.put(job); err != nil {
			return nil, err
		}
	}
	return existing, nil
}

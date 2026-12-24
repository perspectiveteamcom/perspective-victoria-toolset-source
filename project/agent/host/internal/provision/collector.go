package provision

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/sqlprobe"
)

type object = map[string]any

func field(root any, keys ...any) (object, error) {
	v := root
	for _, k := range keys {
		switch key := k.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[key]
		case int:
			a, _ := v.([]any)
			if key >= len(a) {
				return nil, errors.New("invalid configuration array")
			}
			v = a[key]
		}
	}
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return nil, errors.New("missing configuration section")
	}
	return m, nil
}
func collectorConfig(dir string, c settings) error {
	path := filepath.Join(dir, "collector.yaml")
	var v object
	if err := hostconfig.Read(path, &v); err != nil {
		return err
	}
	rec, err := field(v, "receivers")
	if err != nil {
		return err
	}
	if err := cronPipeline(v, dir, c); err != nil {
		return err
	}
	http, err := field(rec, "otlp", "protocols", "http")
	if err != nil {
		return err
	}
	http["endpoint"] = "127.0.0.1:" + c["collector_port"]
	if _, ok := rec["zipkin"]; ok {
		z, err := field(rec, "zipkin")
		if err != nil {
			return err
		}
		z["endpoint"] = "127.0.0.1:" + c["zipkin_port"]
	}
	health, err := field(v, "extensions", "health_check")
	if err != nil {
		return err
	}
	health["endpoint"] = "127.0.0.1:" + c["health_port"]
	prom, err := field(v, "service", "telemetry", "metrics", "readers", 0, "pull", "exporter", "prometheus")
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(c["metrics_port"])
	if err != nil {
		return err
	}
	prom["port"] = port
	res, err := field(v, "processors", "resource/project")
	if err != nil {
		return err
	}
	attrs, ok := res["attributes"].([]any)
	if !ok {
		return errors.New("missing collector resource attributes")
	}
	for _, item := range attrs {
		a, err := field(item)
		if err != nil {
			return err
		}
		if a["key"] == "service.instance.id" {
			a["value"] = c["node"]
		}
	}
	return hostconfig.JSON(path, v)
}
func scrapeConfig(dir string, c settings) error {
	path := filepath.Join(dir, "scrape.yml")
	var v object
	if err := hostconfig.Read(path, &v); err != nil {
		return err
	}
	global, err := field(v, "global", "external_labels")
	if err != nil {
		return err
	}
	global["agent_node"] = c["node"]
	jobs, ok := v["scrape_configs"].([]any)
	if !ok {
		return errors.New("missing scrape configurations")
	}
	for _, row := range jobs {
		job, err := field(row)
		if err != nil {
			return err
		}
		name, _ := job["job_name"].(string)
		key := map[string]string{"collector": "metrics_port", "vmagent": "vmagent_port", "profile-gateway": "profiles_port"}[name]
		if key == "" {
			continue
		}
		config, err := field(job, "static_configs", 0)
		if err != nil {
			return err
		}
		config["targets"] = []string{"127.0.0.1:" + c[key]}
	}
	return hostconfig.JSON(path, v)
}

// StageCron preserves the installed Collector's other pipelines and processors.
func StageCron(dir string, c settings) error {
	var v object
	if err := hostconfig.Read(filepath.Join(c["agent_root"], "collector.yaml"), &v); err != nil {
		return err
	}
	if err := cronPipeline(v, dir, c); err != nil {
		return err
	}
	return hostconfig.JSON(filepath.Join(dir, "collector.yaml"), v)
}

func cronPipeline(v object, dir string, c settings) error {
	rec, err := field(v, "receivers")
	if err != nil {
		return err
	}
	pipes, err := field(v, "service", "pipelines")
	if err != nil {
		return err
	}
	if c["cron_metrics"] == "yes" {
		receiver, err := sqlprobe.Receiver(c)
		if err != nil {
			return err
		}
		rec["sql_query/magento_cron"] = receiver
		pipes["metrics/cron"] = object{"receivers": []string{"sql_query/magento_cron"}, "processors": []string{"memory_limiter", "resource/project", "transform/metric_resource", "batch"}, "exporters": []string{"otlp_http/backend"}}
		if err = hostconfig.Write(filepath.Join(dir, "cron-db-password"), []byte(strings.ReplaceAll(c["cron_db_password"], "$", "$$")), 0640); err != nil {
			return err
		}
	} else {
		delete(rec, "sql_query/magento_cron")
		delete(pipes, "metrics/cron")
	}
	return nil
}

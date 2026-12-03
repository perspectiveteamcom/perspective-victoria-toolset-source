package metricsources

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/nginx"
)

func configure(c hostconfig.Settings, agent, prior string) error {
	if err := Validate(c); err != nil {
		return err
	}
	previous := hostconfig.Settings{}
	if prior != "" {
		v, err := hostconfig.Load(prior)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		previous = v
	}
	jobs := generated(c)
	live, err := reconcile(c, previous, agent, jobs)
	if err != nil {
		return err
	}
	sources := []string{}
	for _, name := range strings.Fields("fpm mysql nginx node opensearch rabbitmq redis varnish") {
		if c["metric_"+name] == "yes" {
			sources = append(sources, name)
		}
	}
	inventory := strings.Join(sources, ",")
	if inventory == "" {
		inventory = "none"
	}
	rows, err := targets(live.byName["vmagent"])
	if err != nil || len(rows) == 0 {
		return errors.New("missing vmagent self-scrape")
	}
	for _, r := range rows {
		labels, ok := r["labels"].(map[string]any)
		if !ok {
			if r["labels"] != nil {
				return errors.New("invalid vmagent scrape labels")
			}
			labels = obj{}
			r["labels"] = labels
		}
		labels["observability_sources_schema"] = "1"
		labels["observability_sources"] = inventory
	}
	var scrape, collector, deployment obj
	for path, value := range map[string]*obj{"scrape.yml": &scrape, "collector.yaml": &collector, "deployment.json": &deployment} {
		if err = hostconfig.Read(filepath.Join(agent, path), value); err != nil {
			return err
		}
		if *value == nil {
			return errors.New("empty " + path)
		}
	}
	ordered := []obj{}
	for _, name := range live.order {
		ordered = append(ordered, live.byName[name])
	}
	scrape["scrape_configs"] = ordered
	if mode := c["metric_nginx"]; mode == "yes" || mode == "no" {
		receivers, _ := collector["receivers"].(map[string]any)
		processors, _ := collector["processors"].(map[string]any)
		service, _ := collector["service"].(map[string]any)
		pipelines, _ := service["pipelines"].(map[string]any)
		if receivers == nil || processors == nil || pipelines == nil {
			return errors.New("invalid collector configuration")
		}
		if mode == "yes" {
			receivers["nginx"] = obj{"endpoint": nginx.Endpoint(c), "collection_interval": "15s"}
			processors["resource/nginx"] = obj{"attributes": []obj{{"key": "service.name", "value": c["project"] + "-nginx", "action": "upsert"}}}
			pipelines["metrics/nginx"] = obj{"receivers": []string{"nginx"}, "processors": []string{"memory_limiter", "resource/project", "resource/nginx", "transform/metric_resource", "batch"}, "exporters": []string{"otlp_http/backend"}}
		} else {
			delete(receivers, "nginx")
			delete(pipelines, "metrics/nginx")
		}
	}
	values := []string{}
	put := func(key, v string) { b := hostconfig.Quoted(v); values = append(values, key+"="+string(b)+"\n") }
	for _, s := range [][2]string{{"redis", "REDIS_ADDR"}, {"mysql", "MYSQL_ADDRESS"}, {"opensearch", "OPENSEARCH_URI"}} {
		if c["metric_"+s[0]] == "yes" {
			put(s[1], c["address_"+s[0]])
		}
	}
	if c["metric_fpm"] == "yes" {
		address := c["fpm_status_address"]
		put("PHP_FPM_SCRAPE_URI", "tcp://"+address+"/fpm-status")
	}
	deployment["metric_sources"] = sources
	deployment["metric_source_inventory"] = obj{"schema": 1, "transport": "vmagent_self_scrape"}
	for _, v := range []struct {
		name  string
		value any
	}{{"scrape.yml", scrape}, {"collector.yaml", collector}, {"managed-metrics.json", obj{"format": 1, "scrape_jobs": jobs}}, {"deployment.json", deployment}} {
		if err = hostconfig.JSON(filepath.Join(agent, v.name), v.value); err != nil {
			return err
		}
	}
	if err = hostconfig.Write(filepath.Join(agent, "exporters", "exporters.env"), []byte(strings.Join(values, "")), 0640); err != nil {
		return err
	}
	if c["metric_mysql"] == "yes" {
		user := hostconfig.Quoted(c["mysql_user"])
		password := hostconfig.Quoted(c["mysql_password"])
		return hostconfig.Write(filepath.Join(agent, "exporters/mysql-exporter.cnf"), []byte(fmt.Sprintf("[client]\nuser=%s\npassword=%s\n", user, password)), 0640)
	}
	return nil
}
func Run(args []string, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("provide an operation and settings file")
	}
	c, err := hostconfig.Load(args[1])
	if err != nil {
		return err
	}
	switch args[0] {
	case "source-checks":
		return json.NewEncoder(out).Encode(Checks(c))
	case "node-existing-check":
		if err = ExistingNode(c); err != nil {
			return err
		}
		if c["metric_node"] == "yes" && c["node_mode"] == "existing" {
			fmt.Fprintln(out, "Node exporter: existing", NodeAddress(c))
		}
		return nil
	case "metrics":
		if len(args) < 3 || len(args) > 4 {
			return errors.New("provide staged agent directory and optional previous settings")
		}
		previous := ""
		if len(args) == 4 {
			previous = args[3]
		}
		return configure(c, args[2], previous)
	}
	return errors.New("unknown metric source operation")
}

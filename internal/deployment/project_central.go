package deployment

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"victoria/internal/configfile"
	"victoria/internal/grafana"
)

func (b bundle) centralFiles() error {
	prefix := grafanaPrefix(b.Slug)
	variable := "OBSERVABILITY_READ_" + strings.ToUpper(strings.ReplaceAll(b.Slug, "-", "_"))
	dashboards, err := grafana.Render(b.root, b.Slug, b.Slug, prefix, prefix)
	if err != nil {
		return err
	}
	if err = b.json("central/dashboard.json", dashboards["overview"]); err != nil {
		return err
	}
	if err = b.json("central/frontend-dashboard.json", dashboards["frontend"]); err != nil {
		return err
	}
	var sources []object
	serviceMetricsUID := ""
	for _, item := range []struct{ name, kind, path string }{{"Metrics", "prometheus", "/metrics"}, {"Logs", "victoriametrics-logs-datasource", "/logs"}, {"Traces", "jaeger", "/traces/select/jaeger"}, {"Profiles", "grafana-pyroscope-datasource", "/profiles"}} {
		data := object{"httpHeaderName1": "Authorization"}
		if item.name == "Metrics" {
			data["httpMethod"] = "POST"
		}
		source := object{"name": b.Slug + " " + item.name, "uid": prefix + "-" + strings.ToLower(item.name), "type": item.kind, "access": "proxy", "url": "http://vmauth:8427" + item.path, "jsonData": data, "secureJsonData": object{"httpHeaderValue1": "Bearer ${" + variable + "}"}}
		grafana.ConfigureSource(source)
		sources = append(sources, source)
		if item.name == "Metrics" {
			health, err := grafana.ServiceMetricsSource(source)
			if err != nil {
				return err
			}
			sources = append(sources, health)
			serviceMetricsUID = health["uid"].(string)
		}
	}
	if err = b.json("central/datasources.yml", object{"apiVersion": 1, "datasources": sources}); err != nil {
		return err
	}
	project := grafana.AlertProject{
		Project: b.Slug, Environment: b.Environment, MetricsUID: prefix + "-metrics", ServiceMetricsUID: serviceMetricsUID, LogsUID: prefix + "-logs", Features: b.Features, HasStorefrontProbe: true,
	}
	project.StorefrontTargets = storefrontTargets(b.Hostname)
	if err = project.LoadBrowserConfig(filepath.Join(b.root, "config/synthetic.json")); err != nil {
		return err
	}
	rules, err := grafana.RenderAlerts(b.root, project)
	if err != nil {
		return err
	}
	if err = b.json("central/"+grafana.AlertsFile, rules); err != nil {
		return err
	}
	if err = b.alerts(); err != nil {
		return err
	}
	services := object{"grafana-server": object{"environment": object{variable: b.value("read_token")}}}
	if _, err := os.Stat(filepath.Join(b.root, SharedProjectAlertsCompose)); os.IsNotExist(err) {
		if err = b.legacyProjectAlerts(services); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err = b.storefrontProbe(services); err != nil {
		return err
	}
	return b.synthetic(services)
}
func (b bundle) legacyProjectAlerts(services object) error {
	if err := b.file("central/read-token", b.value("read_token"), 0600); err != nil {
		return err
	}
	alert, err := b.service("vmalert")
	if err != nil {
		return err
	}
	account := fmt.Sprint(b.tenant["account"])
	alert["command"] = []string{"-rule=/etc/vmalert/alerts.yml", "-datasource.url=http://vmauth:8427/metrics", "-datasource.bearerTokenFile=/run/secrets/read-token", "-notifier.url=http://alertmanager:9093", "-evaluationInterval=30s", "-remoteWrite.url=http://vminsert:8480/insert/" + account + "/prometheus", "-remoteRead.url=http://vmselect:8481/select/" + account + "/prometheus"}
	alert["volumes"] = []string{b.relative + "/central/alerts.yml:/etc/vmalert/alerts.yml:ro", b.relative + "/central/read-token:/run/secrets/read-token:ro"}
	services["vmalert-"+b.Slug] = alert
	return nil
}

func (b bundle) alerts() error {
	alerts, err := configfile.Read(filepath.Join(b.root, "config/alerts.yml"))
	if err != nil {
		return err
	}
	groups, ok := alerts["groups"].([]any)
	if !ok {
		return fmt.Errorf("invalid alert groups")
	}
	for _, entry := range groups {
		g, ok := entry.(object)
		if !ok {
			return fmt.Errorf("invalid alert group")
		}
		rules, ok := g["rules"].([]any)
		if !ok {
			return fmt.Errorf("invalid alert rules")
		}

		for _, v := range rules {
			r, ok := v.(object)
			if !ok {
				return fmt.Errorf("invalid alert rule")
			}
			labels, ok := r["labels"].(object)
			if !ok {
				labels = object{}
				r["labels"] = labels
			}
			labels["project"] = b.Slug
			labels["environment"] = b.Environment
		}
		g["rules"] = rules
	}
	return b.json("central/alerts.yml", alerts)
}
func (b bundle) synthetic(services object) error {
	// Read a fresh copy because the browser probe exports only metrics and logs.
	c, err := configfile.Read(filepath.Join(b.stage, "agent/collector.yaml"))
	if err != nil {
		return err
	}
	c["receivers"] = object{"otlp": object{"protocols": object{"http": object{"endpoint": "0.0.0.0:4318"}}}}
	if err = set(c, 96, "processors", "memory_limiter", "limit_mib"); err != nil {
		return err
	}
	if err = set(c, 24, "processors", "memory_limiter", "spike_limit_mib"); err != nil {
		return err
	}
	delete(c, "connectors")
	pipelines := object{}
	for _, signal := range []string{"metrics", "logs"} {
		processors := []string{"memory_limiter", "resource/project", "transform/privacy", "batch"}
		if signal == "metrics" {
			processors = append(processors, "transform/metric_resource", "deltatocumulative")
		}
		pipelines[signal] = object{"receivers": []string{"otlp"}, "processors": processors, "exporters": []string{"otlp_http/backend"}}
	}
	if err = set(c, pipelines, "service", "pipelines"); err != nil {
		return err
	}
	if err = set(c, "http://vmauth:8427", "exporters", "otlp_http/backend", "endpoint"); err != nil {
		return err
	}
	if err = b.json("central/synthetic-collector.yaml", c); err != nil {
		return err
	}
	probe := boundedName("synthetic-collector-"+b.Slug, 63)
	queue := "synthetic-queue-" + b.Slug
	synthetic, err := configfile.Read(filepath.Join(b.root, "config/synthetic.json"))
	if err != nil {
		return err
	}
	synthetic["origin"] = "https://" + b.Hostname
	synthetic["service"] = b.Slug + "-synthetic"
	synthetic["collector"] = "http://" + probe + ":4318"
	synthetic["ignoreHTTPSErrors"] = false
	delete(synthetic, "connectHost")
	journeys, ok := synthetic["journeys"].([]any)
	if !ok {
		return fmt.Errorf("invalid synthetic journeys")
	}
	for _, v := range journeys {
		j, ok := v.(object)
		if !ok {
			return fmt.Errorf("invalid journey")
		}
		if j["name"] == "empty-cart" {
			j["path"] = "/checkout/cart/"
		}
	}
	if err = configfile.JSON(filepath.Join(b.stage, "central/synthetic.json"), synthetic, 0644); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(b.root, SharedSyntheticCompose)); err == nil {
		return b.json("central/compose.yaml", object{"services": services})
	} else if !os.IsNotExist(err) {
		return err
	}
	collector, err := b.service("collector")
	if err != nil {
		return err
	}
	services[probe] = object{"image": collector["image"], "restart": "unless-stopped", "user": "0:0", "command": []string{"--config=/etc/otel/config.yaml"}, "networks": []string{"backend"}, "environment": object{"INGEST_TOKEN": b.value("ingest_token")}, "mem_limit": "128m", "volumes": []string{b.relative + "/central/synthetic-collector.yaml:/etc/otel/config.yaml:ro", queue + ":/var/lib/otelcol"}}
	browser, err := b.service("synthetic")
	if err != nil {
		return err
	}
	browser["networks"] = []string{"backend"}
	delete(browser, "extra_hosts")
	browser["volumes"] = []string{b.relative + "/central/synthetic.json:/app/config.json:ro"}
	browser["env_file"] = []object{{"path": b.relative + "/central/synthetic-auth.env", "required": false}}
	services["synthetic-"+b.Slug] = browser
	return b.json("central/compose.yaml", object{"services": services, "volumes": object{queue: object{}}})
}

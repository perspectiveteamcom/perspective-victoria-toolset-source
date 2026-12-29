package grafana

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"

	"victoria/internal/configfile"
)

//go:embed central-alerts.yaml
var centralAlerts []byte

// InstallCentralAlerts provisions one rule for the entire Grafana organization.
// The caller must restart vmagent if the single-file scrape mount was replaced.
func InstallCentralAlerts(root string) (bool, error) {
	base := filepath.Join(root, "config/grafana-central/provisioning")
	if err := ensureOperationsMetrics(filepath.Join(base, "datasources")); err != nil {
		return false, err
	}
	changed, err := ensureAlertScrape(filepath.Join(root, "config/scrape-central.json"))
	if err != nil {
		return false, err
	}
	path := filepath.Join(base, "alerting/observability-central.yaml")
	current, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return changed, err
	}
	if bytes.Equal(current, centralAlerts) {
		return changed, nil
	}
	return changed, configfile.Write(path, centralAlerts, 0644)
}

// Installations using a prebuilt Compose file may never have run render-central.
// Add only the missing metrics source and preserve existing operations settings.
func ensureOperationsMetrics(dir string) error {
	path := filepath.Join(dir, "operations.yml")
	doc, err := configfile.Read(path)
	if os.IsNotExist(err) {
		// Respect sites using the alternative extension for file provisioning.
		other := filepath.Join(dir, "operations.yaml")
		doc, err = configfile.Read(other)
		if err == nil {
			path = other
		}
	}
	if err == nil {
		for _, raw := range list(doc["datasources"]) {
			src := obj(raw)
			if src["uid"] == "operations-metrics" && src["type"] == "prometheus" {
				return nil
			}
		}
		return fmt.Errorf("%s must provide the operations-metrics Prometheus data source", path)
	}
	if !os.IsNotExist(err) {
		return err
	}
	source := object{
		"name": "Operations Metrics", "uid": "operations-metrics", "type": "prometheus",
		"access": "proxy", "url": "http://vmselect:8481/select/1/prometheus",
		"jsonData": object{"httpMethod": "POST", "prometheusType": "Prometheus", "prometheusVersion": "2.50.0", "manageAlerts": false},
	}
	return configfile.JSON(path, object{"apiVersion": 1, "datasources": []object{source}}, 0644)
}

func ensureAlertScrape(path string) (bool, error) {
	doc, err := configfile.Read(path)
	if err != nil {
		return false, err
	}
	jobs, ok := doc["scrape_configs"].([]any)
	if !ok {
		return false, fmt.Errorf("%s: expected a scrape_configs list", path)
	}
	for _, job := range jobs {
		if obj(job)["job_name"] == "grafana-alerting" {
			return false, nil
		}
	}
	// Keep the self-scrape private and avoid ingesting unrelated Grafana metrics.
	doc["scrape_configs"] = append(jobs, object{
		"job_name": "grafana-alerting", "scrape_interval": "15s",
		"static_configs": []object{{"targets": []string{"grafana-server:3000"}}},
		"metric_relabel_configs": []object{{
			"action": "keep", "source_labels": []string{"__name__"},
			"regex": "grafana_alerting_rule_evaluation_failures_total",
		}},
	})
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return true, configfile.JSON(path, doc, info.Mode().Perm())
}

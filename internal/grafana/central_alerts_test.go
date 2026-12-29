package grafana

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"victoria/internal/configfile"
)

func TestCentralEvaluationFailures(t *testing.T) {
	root := t.TempDir()
	scrape := filepath.Join(root, "config/scrape-central.json")
	if err := configfile.JSON(scrape, object{
		"global":         object{"scrape_interval": "42s"},
		"scrape_configs": []object{{"job_name": "custom"}},
	}, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		changed, err := InstallCentralAlerts(root)
		if err != nil || changed != (i == 0) {
			t.Fatalf("install %d: changed=%v err=%v", i, changed, err)
		}
	}
	read := func(path string) object {
		t.Helper()
		doc, err := configfile.Read(path)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	doc := read(scrape)
	jobs := list(doc["scrape_configs"])
	if obj(doc["global"])["scrape_interval"] != "42s" || len(jobs) != 2 || obj(jobs[0])["job_name"] != "custom" {
		t.Fatalf("scrape settings changed or duplicate job: %v", doc)
	}
	if info, err := os.Stat(scrape); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("scrape file permissions changed")
	}
	job := obj(jobs[1])
	target := obj(list(job["static_configs"])[0])
	filter := obj(list(job["metric_relabel_configs"])[0])
	if job["job_name"] != "grafana-alerting" || list(target["targets"])[0] != "grafana-server:3000" ||
		filter["action"] != "keep" || filter["regex"] != "grafana_alerting_rule_evaluation_failures_total" {
		t.Fatalf("unexpected Grafana scrape: %v", job)
	}
	dir := filepath.Join(root, "config/grafana-central/provisioning")
	source := obj(list(read(filepath.Join(dir, "datasources/operations.yml"))["datasources"])[0])
	if source["uid"] != "operations-metrics" || source["url"] != "http://vmselect:8481/select/1/prometheus" || source["isDefault"] == true {
		t.Fatalf("unexpected operations source: %v", source)
	}
	groups := list(read(filepath.Join(dir, "alerting/observability-central.yaml"))["groups"])
	if len(groups) != 1 || obj(groups[0])["interval"] != "30s" || len(list(obj(groups[0])["rules"])) != 1 {
		t.Fatalf("expected one shared rule: %v", groups)
	}
	rule := obj(list(obj(groups[0])["rules"])[0])
	if rule["for"] != "5m" || rule["execErrState"] != "Alerting" || rule["noDataState"] != "Alerting" {
		t.Fatalf("central outages must use a five-minute pending period: %v", rule)
	}
	labels := obj(rule["labels"])
	if labels["alert_scope"] != "central" || labels["notification"] != "central" ||
		labels["managed_by"] != "observability" || labels["project"] != nil || labels["environment"] != nil {
		t.Fatalf("unexpected routing labels: %v", labels)
	}
	query := obj(list(rule["data"])[0])
	expr := str(obj(query["model"])["expr"])
	if query["datasourceUid"] != source["uid"] || !strings.Contains(expr, "sum(increase("+str(filter["regex"])) ||
		!strings.Contains(expr, `up{job="grafana-alerting"}`) {
		t.Fatalf("central query does not match the scrape: %v", query)
	}
}

func TestInstallLegacyProjectAlerts(t *testing.T) {
	root := t.TempDir()
	if err := configfile.Write(filepath.Join(root, "config/grafana/alerting/slack-template.yaml"), []byte("apiVersion: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := configfile.JSON(filepath.Join(root, "config/scrape-central.json"), object{"scrape_configs": []object{}}, 0644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "config/grafana-central/provisioning")
	source := filepath.Join(dir, "datasources/operations.yml")
	original := "datasources: [{uid: operations-metrics, type: prometheus, url: 'http://custom'}]\n"
	if err := configfile.Write(source, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"shop-a", "shop-b"} {
		p := AlertProject{Project: project, Environment: "prod", MetricsUID: "tenant-metrics"}
		rule, err := p.rule("mysql", object{"title": "MySQL unavailable", "for": "30s", "severity": "critical", "query": "mysql_up"})
		if err != nil || rule["execErrState"] != "KeepLast" || rule["noDataState"] != "KeepLast" {
			t.Fatalf("new project rule: %v, %v", rule, err)
		}
		rule["execErrState"] = "Error"
		group := object{"folder": "Alerts · " + project, "rules": []object{rule}}
		bundle := filepath.Join(root, project)
		if err := configfile.JSON(filepath.Join(bundle, AlertsFile), object{"groups": []object{group}}, 0600); err != nil {
			t.Fatal(err)
		}
		if err := InstallAlerts(root, bundle, project); err != nil {
			t.Fatal(err)
		}
		doc, err := configfile.Read(filepath.Join(dir, "alerting", project+".json"))
		if err != nil {
			t.Fatal(err)
		}
		installed := obj(list(obj(list(doc["groups"])[0])["rules"])[0])
		if installed["execErrState"] != "KeepLast" || installed["for"] != "30s" || installed["uid"] != rule["uid"] ||
			obj(installed["labels"])["project"] != project || obj(installed["labels"])["notification"] != "incident" {
			t.Fatalf("legacy rule: %v", installed)
		}
	}
	if data, err := os.ReadFile(source); err != nil || string(data) != original {
		t.Fatal("existing Operations Metrics settings were overwritten")
	}
	files, err := os.ReadDir(filepath.Join(dir, "alerting"))
	if err != nil || len(files) != 4 {
		t.Fatalf("expected two projects, a shared alert and the Slack template, got %v (%v)", files, err)
	}
}

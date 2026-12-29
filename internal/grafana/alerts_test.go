package grafana

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"victoria/internal/configfile"
	"victoria/internal/testinstallation"
)

func TestAlertProvisioningPerProject(t *testing.T) {
	installation := testinstallation.Root(t)
	root := t.TempDir()
	for _, path := range []string{"config/grafana/alerting/rules.yaml", "config/grafana/alerting/slack-template.yaml", "config/scrape-central.json"} {
		data, err := os.ReadFile(filepath.Join(installation, path))
		if err != nil {
			t.Fatal(err)
		}
		if err := configfile.Write(filepath.Join(root, path), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	metrics := object{"name": "Metrics", "uid": "stage-metrics", "jsonData": object{"customQueryParameters": "timeout=4s"}}
	health, err := ServiceMetricsSource(metrics)
	if err != nil {
		t.Fatal(err)
	}
	if got := obj(health["jsonData"])["customQueryParameters"]; got != "latency_offset=1s&timeout=4s" ||
		obj(metrics["jsonData"])["customQueryParameters"] != "timeout=4s" {
		t.Fatalf("latency offset must affect only the service datasource: %v", got)
	}
	p := AlertProject{Project: "shop-stage", Environment: "staging", MetricsUID: "stage-metrics", ServiceMetricsUID: str(health["uid"]), LogsUID: "stage-logs"}
	getRules := func(p AlertProject) (object, map[string]object) {
		t.Helper()
		doc, err := RenderAlerts(root, p)
		if err != nil {
			t.Fatal(err)
		}
		groups := doc["groups"].([]object)
		rules := map[string]object{}
		for _, group := range groups {
			for _, rule := range group["rules"].([]object) {
				id := str(obj(rule["labels"])["alert_template"])
				rules[id] = rule
				if rule["execErrState"] != "KeepLast" || rule["noDataState"] != "KeepLast" {
					t.Fatalf("%s must retain its state during central failures", id)
				}
				switch id {
				case "mysql", "search", "redis", "varnish", "fpm":
					if group["interval"] != "10s" || rule["for"] != "30s" {
						t.Fatalf("service alert %s should require sustained failure", id)
					}
					if rule["data"].([]object)[0]["datasourceUid"] != p.ServiceMetricsUID {
						t.Fatalf("service alert %s should query the service metrics source", id)
					}
				case "storefront", "storefront-access", "storefront-probe", "agent-missing":
					if group["interval"] != "10s" {
						t.Fatalf("%s needs fast evaluation", id)
					}
				case "errors":
					if group["interval"] != "15m" || rule["for"] != "2h" || rule["keepFiringFor"] != "4h" {
						t.Fatalf("unexpected Magento error alert timing: %v", rule)
					}
				case "latency":
					if group["interval"] != "15m" || rule["for"] != "2h" || rule["keepFiringFor"] != "4h" {
						t.Fatalf("unexpected Magento latency alert timing: %v", rule)
					}
				default:
					if group["interval"] != "30s" {
						t.Fatalf("unexpected evaluation interval for %s: %s", id, group["interval"])
					}
				}
			}
		}
		return doc, rules
	}
	_, initial := getRules(p)
	if initial["http5xx"]["isPaused"] != true || initial["storefront"]["isPaused"] != false || initial["storefront-probe"]["isPaused"] != true {
		t.Fatal("unexpected flags for a project without otel")
	}
	for id, rule := range initial {
		q := obj(rule["data"].([]object)[0]["model"])
		if expr := str(q["expr"]); !strings.Contains(expr, `project="shop-stage"`) && id != "browser-journey" && id != "browser-runner" {
			t.Fatalf("%s has no project selector: %s", id, expr)
		}
	}
	errorRule := initial["errors"]
	data := errorRule["data"].([]object)
	const day = 86400
	wantOffsets := []int{0, 6 * day, 7 * day, 8 * day}
	if len(data) != len(wantOffsets)+1 || errorRule["condition"] != "E" {
		t.Fatalf("expected current and three prior-week log queries: %v", data)
	}
	for i, want := range wantOffsets {
		window := obj(data[i]["relativeTimeRange"])
		if data[i]["datasourceUid"] != p.LogsUID || window["to"] != want || window["from"] != want+day {
			t.Fatalf("log query %d: %v", i, data[i])
		}
	}
	for _, id := range []string{"latency", "bot-traffic"} {
		expr := str(obj(initial[id]["data"].([]object)[0]["model"])["expr"])
		for _, offset := range []string{"offset 7d", "offset 14d", "offset 21d"} {
			if !strings.Contains(expr, offset) {
				t.Fatalf("%s missing %s", id, offset)
			}
		}
	}
	latency := initial["latency"]["data"].([]object)
	latencyQuery := str(obj(latency[0]["model"])["expr"])
	for _, part := range []string{"avg without(history_week)", "[24h] offset 7d", "[24h] offset 14d", "[24h] offset 21d"} {
		if !strings.Contains(latencyQuery, part) {
			t.Fatalf("daily latency query missing %s", part)
		}
	}
	if strings.Contains(latencyQuery, "[30m]") || obj(latency[1]["model"])["expression"] != "$A > 1.5" {
		t.Fatal("latency should compare the daily p95 with 1.5 times the historical mean")
	}
	for _, id := range []string{"cron", "fpm-queue", "slo-burn"} {
		if initial[id]["isPaused"] != false {
			t.Fatalf("%s was paused by default", id)
		}
	}

	override := filepath.Join(root, "config/projects/shop-stage.alerts.yaml")
	if err := configfile.Write(override, []byte(`rules:
  redis:
    enabled: false
  custom:
    title: Custom test
    severity: warning
    for: 0s
    query: vector(0)
`), 0600); err != nil {
		t.Fatal(err)
	}
	p.Features = []string{"otel", "profiles"}
	p.HasStorefrontProbe = true
	p.StorefrontTargets = []string{"https://shop.example/"}
	if err := p.LoadBrowserConfig(filepath.Join(installation, "config", "synthetic.json")); err != nil {
		t.Fatal(err)
	}
	document, customized := getRules(p)
	if customized["redis"]["isPaused"] != true || customized["http5xx"]["isPaused"] != true ||
		customized["http5xx"]["uid"] != initial["http5xx"]["uid"] || customized["storefront"]["isPaused"] != false {
		t.Fatal("overrides or UID stability failed")
	}
	for _, id := range []string{"browser-journey", "browser-runner"} {
		if initial[id]["isPaused"] != true || customized[id]["isPaused"] != false {
			t.Fatalf("%s must follow the configured browser inventory", id)
		}
	}
	if obj(customized["storefront-access"]["labels"])["notification"] != "monitoring" ||
		obj(customized["storefront"]["labels"])["notification"] != "incident" {
		t.Fatal("storefront failures and monitoring access denials must have different routes")
	}
	coverageQuery := str(obj(customized["storefront-probe"]["data"].([]object)[0]["model"])["expr"])
	if customized["storefront-probe"]["isPaused"] != false || !strings.Contains(coverageQuery, `"instance", "https://shop.example/"`) {
		t.Fatal("storefront coverage must include configured targets before their first result")
	}
	prod := p
	prod.Project, prod.Environment = "shop-prod", "production"
	_, independent := getRules(prod)
	if independent["redis"]["isPaused"] != false || independent["redis"]["uid"] == customized["redis"]["uid"] {
		t.Fatal("stage override changed another project")
	}

	bundle := filepath.Join(root, "bundle")
	install := func(document object) {
		t.Helper()
		if err := configfile.JSON(filepath.Join(bundle, AlertsFile), document, 0600); err != nil {
			t.Fatal(err)
		}
		if err := InstallAlerts(root, bundle, p.Project); err != nil {
			t.Fatal(err)
		}
	}
	groups := document["groups"].([]object)
	for _, group := range groups[1:] {
		groups[0]["rules"] = append(groups[0]["rules"].([]object), group["rules"].([]object)...)
	}
	document["groups"] = groups[:1]
	install(document)
	if err := os.Remove(override); err != nil {
		t.Fatal(err)
	}
	document, _ = getRules(p)
	install(document)
	installed, err := configfile.Read(filepath.Join(root, "config/grafana-central/provisioning/alerting/shop-stage.json"))
	if err != nil {
		t.Fatal(err)
	}
	deleted := list(installed["deleteRules"])
	if len(deleted) != 1 || obj(deleted[0])["uid"] != customized["custom"]["uid"] {
		t.Fatalf("removed custom rule was not marked for deletion: %v", deleted)
	}
}

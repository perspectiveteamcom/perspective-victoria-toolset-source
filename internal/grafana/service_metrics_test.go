package grafana

import "testing"

func TestRefreshMetricsSourcesDisablesDiscoveryOnExistingSources(t *testing.T) {
	const tenantURL = "http://vmauth:8427/metrics"
	metrics := object{"type": "prometheus", "url": tenantURL, "uid": "shop-metrics"}
	health := object{
		"type": "prometheus", "url": tenantURL, "uid": "shop-health",
		"jsonData": object{"manageAlerts": true, "customQueryParameters": "latency_offset=1s"},
	}
	external := object{"type": "prometheus", "url": "https://prometheus.example", "jsonData": object{"manageAlerts": true}}
	doc := object{"datasources": []any{metrics, health, external}}
	if !refreshMetricsSources(doc, health) || refreshMetricsSources(doc, health) {
		t.Fatal("expected the first refresh to change existing sources and the second to be a no-op")
	}
	if obj(metrics["jsonData"])["manageAlerts"] != false || obj(health["jsonData"])["manageAlerts"] != false {
		t.Fatal("tenant sources should have discovery disabled")
	}
	if obj(health["jsonData"])["customQueryParameters"] != "latency_offset=1s" || obj(external["jsonData"])["manageAlerts"] != true {
		t.Fatal("refresh must preserve query settings and external data source alert management")
	}
}

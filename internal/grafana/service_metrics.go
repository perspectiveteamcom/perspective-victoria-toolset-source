package grafana

import (
	"maps"
	"net/url"
	"strings"
)

// VictoriaMetrics datasources supply queries for Grafana-managed rules.
func configureMetricsRuleDiscovery(source object) bool {
	if source["type"] != "prometheus" {
		return false
	}
	switch source["url"] {
	case "http://vmauth:8427/metrics", "http://vmselect:8481/select/1/prometheus":
		data := ensure(source, "jsonData")
		if data["manageAlerts"] != false {
			data["manageAlerts"] = false
			return true
		}
	}
	return false
}

// ServiceMetricsSource keeps the query latency offset for other dashboards and rules.
func ServiceMetricsSource(metrics object) (object, error) {
	data := maps.Clone(obj(metrics["jsonData"]))
	if data == nil {
		data = object{}
	}
	params, err := url.ParseQuery(str(data["customQueryParameters"]))
	if err != nil {
		return nil, err
	}
	params.Set("latency_offset", "1s")
	data["customQueryParameters"] = params.Encode()
	health := maps.Clone(metrics)
	health["jsonData"] = data
	health["uid"] = strings.TrimSuffix(str(metrics["uid"]), "-metrics") + "-health"
	health["name"] = str(metrics["name"]) + " (service health)"
	health["isDefault"] = false
	return health, nil
}

func addServiceMetricsSource(doc, health object) bool {
	sources := list(doc["datasources"])
	for _, source := range sources {
		if str(obj(source)["uid"]) == str(health["uid"]) {
			return false
		}
	}
	doc["datasources"] = append(sources, health)
	return true
}

func refreshMetricsSources(doc, health object) bool {
	changed := health != nil && addServiceMetricsSource(doc, health)
	for _, v := range list(doc["datasources"]) {
		if configureMetricsRuleDiscovery(obj(v)) {
			changed = true
		}
	}
	return changed
}

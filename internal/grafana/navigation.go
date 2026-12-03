package grafana

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"victoria/internal/configfile"
)

type object = configfile.Object

func obj(value any) object { v, _ := value.(object); return v }
func list(value any) []any { v, _ := value.([]any); return v }
func str(value any) string { v, _ := value.(string); return v }
func ensure(o object, key string) object {
	child := obj(o[key])
	if child == nil {
		child = object{}
		o[key] = child
	}
	return child
}

func ConfigureSource(source object) {
	uid := str(source["uid"])
	switch source["type"] {
	case "prometheus":
		configureMetricsRuleDiscovery(source)
	case "jaeger":
		data := ensure(source, "jsonData")
		data["publicUrl"] = "/jaeger/" + uid
		delete(data, "nodeGraph")
	case "victoriametrics-logs-datasource":
		data := ensure(source, "jsonData")
		data["vmuiUrl"] = "/logs/" + uid + "/select/vmui/"
		fields := slices.DeleteFunc(list(data["derivedFields"]), func(v any) bool { return obj(v)["name"] == "trace_id" })
		data["derivedFields"] = append(fields, object{"name": "trace_id", "matcherType": "label", "matcherRegex": "trace_id", "url": "/jaeger/" + strings.TrimSuffix(uid, "-logs") + "-traces/trace/$${__value.raw}", "urlDisplayLabel": "View in Jaeger"})
	}
}

func viewerLink(kind, prefix string, vars map[string]bool) string {
	signal := "logs"
	if kind == "jaeger" {
		signal = "traces"
	}
	uid := prefix + "-" + signal
	if vars["ds_"+signal] {
		uid = "${ds_" + signal + "}"
	}
	link := "/" + kind + "/" + uid + "/open?from=${__from}&to=${__to}"
	for _, pair := range [][2]string{{"project", "project"}, {"environment", "environment"}, {"server", "server_name"}, {"service", "service"}} {
		if vars[pair[1]] && (pair[0] != "service" || kind == "jaeger") {
			link += "&" + pair[0] + "=${" + pair[1] + ":percentencode}"
		}
	}
	return link
}

func ConfigureNavigation(dashboard object, prefix string) {
	templating := obj(dashboard["templating"])
	vars := map[string]bool{}
	for _, v := range list(templating["list"]) {
		vars[str(obj(v)["name"])] = true
	}
	logs := viewerLink("logs", prefix, vars)
	legacy := []string{"Explore logs", "Explore traces", "Service logs", "Jaeger UI / graphs", "Full Jaeger UI / trace graphs", "Jaeger", "Logs", "Traces"}
	links := slices.DeleteFunc(list(dashboard["links"]), func(item any) bool { return slices.Contains(legacy, str(obj(item)["title"])) })
	for _, pair := range [][2]string{{"Logs", logs}, {"Traces", viewerLink("jaeger", prefix, vars)}} {
		links = append(links, object{"title": pair[0], "type": "link", "url": pair[1], "targetBlank": true, "includeVars": false, "keepTime": false})
	}
	dashboard["links"] = links
	if items, ok := templating["list"].([]any); ok {
		templating["list"] = slices.DeleteFunc(items, func(v any) bool { name := obj(v)["name"]; return name == "log_service" || name == "log_source" })
	}
	dashboard["panels"] = cleanPanels(list(dashboard["panels"]), logs)
}

const issueID = ` | copy "browser.error.message" as issue_message | replace_regexp ("https?://[^[:space:]]+", "[url]") at issue_message | format "v1:<base64encode:service.name>:<base64encode:deployment.environment.name>:<base64encode:browser.error.kind>:<base64encode:browser.error.type>:<base64encode:issue_message>:<base64encode:browser.error.source>:<base64encode:browser.error.line>:<base64encode:browser.error.column>" as issue_key | hash(issue_key) as issue_hash | format "issue-<issue_hash>" as issue_id | delete issue_key, issue_hash`

func cleanPanels(panels []any, logs string) []any {
	result := make([]any, 0, len(panels))
	for _, v := range panels {
		p := obj(v)
		if slices.Contains([]string{"logs", "traces", "jaegertracing-jaeger-panel"}, str(p["type"])) {
			continue
		}
		if children, ok := p["panels"]; ok {
			nested := cleanPanels(list(children), logs)
			if p["collapsed"] == true && len(nested) == 0 {
				continue
			}
			p["panels"] = nested
		}
		for _, override := range list(obj(p["fieldConfig"])["overrides"]) {
			for _, value := range list(obj(override)["properties"]) {
				prop := obj(value)
				if prop["id"] != "links" {
					continue
				}
				for _, value := range list(prop["value"]) {
					link := obj(value)
					if link["title"] == "View issue occurrences" {
						link["targetBlank"] = true
						link["url"] = logs + "&view=browser&path=${path:percentencode}&issue=${__data.fields.issue_id}&pipeline=" + strings.ReplaceAll(url.QueryEscape(issueID), "+", "%20")
					}
				}
			}
		}
		if fmt.Sprint(p["id"]) == "35" && p["type"] == "text" {
			ensure(p, "options")["content"] = "Browser issues group repeated errors across pages. Click an error to open its occurrences in Logs. Counts use the selected time range and URL filter. Open Logs to inspect individual browser events or report-only CSP observations."
		}
		result = append(result, p)
	}
	return result
}

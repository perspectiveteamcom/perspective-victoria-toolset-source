package grafana

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"victoria/internal/configfile"
)

const AlertsFile = "grafana-alerts.json"

type AlertProject struct {
	Project, Environment, MetricsUID, LogsUID string
	ServiceMetricsUID                         string
	Features                                  []string
	HasStorefrontProbe                        bool
	StorefrontTargets                         []string
	BrowserInterval                           int
	BrowserJourneys                           []string
}

type queryScope struct {
	Project, Environment, Scope                               string
	HTTPCount, HTTPRouteCount, Buckets, RouteCount            string
	HTTP5xx, HTTPRejected                                     string
	LogFilter, MagentoLogs, ErrorLogPredicate, MagentoMetrics string
	Objective                                                 float64
	BrowserInterval                                           int
	BrowserJourneys, StorefrontTargets                        []string
}

func (p AlertProject) scope() queryScope {
	project, environment := strconv.Quote(p.Project), strconv.Quote(p.Environment)
	scope := "project=" + project + ",environment=" + environment
	http := "project=" + project + ",deployment_environment_name=" + environment + ",service_name=" + strconv.Quote(p.Project+"-magento")
	routes := http + `,magento_route=~"cms_index_index|home|catalog_product_view|catalog_category_view|catalogsearch_result_index|checkout_cart_index|checkout_index_index|checkout_onepage_success|customer_account_loginPost"`
	logStream := `{project=` + project + `,deployment.environment.name=` + environment + `}`
	magentoLogs := `{project=` + project + `,deployment.environment.name=` + environment + `,service.name=` + strconv.Quote(p.Project+"-magento") + `}`
	errorLogs := `(severity:~"(?i)^(error|critical|alert|emergency|fatal)$" OR severity_text:~"(?i)^(error|critical|alert|emergency|fatal)$" OR severity_number:>="17" OR _level:~"(?i)^(error|critical|alert|emergency|fatal)$" OR log.file.name:="exception.log" OR _msg:~"(?i)\\b[A-Za-z_]+[.](ERROR|CRITICAL|ALERT|EMERGENCY|FATAL):")`
	return queryScope{
		Project: project, Environment: environment, Scope: scope,
		MagentoMetrics: http, BrowserInterval: p.BrowserInterval, BrowserJourneys: p.BrowserJourneys,
		StorefrontTargets: p.StorefrontTargets,
		HTTPCount:         "magento_http_server_duration_seconds_count{" + http + "}",
		HTTPRouteCount:    "magento_http_server_duration_seconds_count{" + http + `,magento_route!=""}`,
		Buckets:           "magento_http_server_duration_seconds_bucket{" + routes + "}",
		RouteCount:        "magento_http_server_duration_seconds_count{" + routes + "}",
		HTTP5xx:           "magento_http_server_duration_seconds_count{" + http + `,http_response_status_code=~"5.."}`,
		HTTPRejected:      "magento_http_server_duration_seconds_count{" + http + `,http_response_status_code=~"403|429"}`,
		LogFilter:         logStream + " " + errorLogs,
		MagentoLogs:       magentoLogs, ErrorLogPredicate: errorLogs,
	}
}

func (p AlertProject) query(value string, httpFallback bool, objective float64) (string, error) {
	scope := p.scope()
	scope.Objective = objective
	native, err := renderQuery(scope, value)
	if err != nil || !httpFallback {
		return native, err
	}
	// Older agents expose HTTP server spans instead of the Magento HTTP histogram.
	// Evaluate the entire expression with one source so its numerator, denominator
	// and historical baseline always have the same population and units.
	span := scope
	spanSelector := func(selector string) string {
		selector = strings.ReplaceAll(selector, "magento_route", "span_name")
		selector = strings.Replace(selector, "{", `{span_kind="SPAN_KIND_SERVER",`, 1)
		if !strings.Contains(selector, "span_name=") {
			selector = strings.Replace(selector, "{", `{span_name=~"Magento HTTP request|[A-Za-z][A-Za-z0-9_]*",`, 1)
		}
		selector = strings.ReplaceAll(selector, "magento_http_server_duration_seconds_count", "traces_span_metrics_calls_total")
		return strings.ReplaceAll(selector, "magento_http_server_duration_seconds_bucket", "traces_span_metrics_duration_milliseconds_bucket")
	}
	span.HTTPCount, span.HTTPRouteCount = spanSelector(scope.HTTPCount), spanSelector(scope.HTTPRouteCount)
	span.HTTP5xx, span.HTTPRejected = spanSelector(scope.HTTP5xx), spanSelector(scope.HTTPRejected)
	span.Buckets, span.RouteCount = spanSelector(scope.Buckets), spanSelector(scope.RouteCount)
	fallback, err := renderQuery(span, value)
	if err != nil {
		return "", err
	}
	fallback = strings.ReplaceAll(fallback, "magento_route", "span_name")
	return "((" + native + ") and on() count(" + scope.HTTPCount + ")) or on() label_move((" + fallback + `), "span_name", "magento_route")`, nil
}

func renderQuery(scope queryScope, value string) (string, error) {
	functions := template.FuncMap{
		"service": func(health, jobs string) string {
			labels := " by(job, instance, agent_node) "
			job := "job=~" + strconv.Quote(jobs) + "," + scope.Scope
			scrape := "min" + labels + "(last_over_time(up{" + job + "}[30s]))"
			// Scrape failures are reported by the collection rule.
			return "((min" + labels + "(last_over_time(" + health + "{" + job + "}[30s])) and (" + scrape + " == 1)) or (0 * " + scrape + " + 1))"
		},
		"requests": func(window, offset string) string {
			return totalRequests(scope.HTTPCount, window, offset)
		},
		"routeP95":      scope.routeP95,
		"weeklyP95Mean": scope.weeklyP95Mean,
		"rejectShare":   scope.rejectShare,
		"seasonal":      scope.seasonal,
		"browser":       scope.browser,
		"storefrontTargets": func() string {
			return expectedSeries("instance", scope.StorefrontTargets)
		},
	}
	t, err := template.New("query").Funcs(functions).Option("missingkey=error").Parse(value)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	err = t.Execute(&out, scope)
	return strings.TrimSpace(out.String()), err
}

func RenderAlerts(root string, p AlertProject) (object, error) {
	if !slug.MatchString(p.Project) || p.Environment == "" || p.MetricsUID == "" || p.LogsUID == "" {
		return nil, errors.New("alerts require a project, environment and tenant data sources")
	}
	defaults, err := configfile.Read(filepath.Join(root, "config/grafana/alerting/rules.yaml"))
	if err != nil {
		return nil, err
	}
	defs := obj(defaults["rules"])
	if len(defs) == 0 {
		return nil, errors.New("missing default Grafana alert rules")
	}
	overridePath := filepath.Join(root, "config/projects", p.Project+".alerts.yaml")
	overrides, err := configfile.Read(overridePath)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		patches := obj(overrides["rules"])
		if len(overrides) != 1 || patches == nil {
			return nil, fmt.Errorf("expected a rules mapping in %s", overridePath)
		}
		for id, value := range patches {
			patch := obj(value)
			if patch == nil {
				return nil, fmt.Errorf("invalid alert override %s", id)
			}
			base := ensure(defs, id)
			if _, hasPrevious := patch["previous"]; hasPrevious {
				if base["history"] != nil && patch["condition"] == nil {
					return nil, fmt.Errorf("alert override %s: previous needs an explicit A/B condition", id)
				}
				delete(base, "history")
			}
			for k, v := range patch {
				base[k] = v
			}
		}
	}
	ids := make([]string, 0, len(defs))
	for id := range defs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var rules, serviceRules, logRegressionRules, latencyRules []object
	service := p
	if service.ServiceMetricsUID != "" {
		service.MetricsUID = service.ServiceMetricsUID
	}
	for _, id := range ids {
		ruleProject, group := p, &rules
		switch id {
		case "mysql", "search", "redis", "varnish", "fpm", "storefront", "storefront-access", "storefront-probe", "agent-missing":
			ruleProject, group = service, &serviceRules
		case "errors":
			group = &logRegressionRules
		case "latency":
			group = &latencyRules
		}
		r, err := ruleProject.rule(id, obj(defs[id]))
		if err != nil {
			return nil, fmt.Errorf("alert %s: %w", id, err)
		}
		*group = append(*group, r)
	}
	folder := "Alerts · " + p.Project
	groups := []object{
		{"orgId": 1, "name": "Observability", "folder": folder, "interval": "30s", "rules": rules},
		{"orgId": 1, "name": "Service availability", "folder": folder, "interval": "10s", "rules": serviceRules},
		{"orgId": 1, "name": "Magento error trends", "folder": folder, "interval": "15m", "rules": logRegressionRules},
		{"orgId": 1, "name": "Magento latency trends", "folder": folder, "interval": "15m", "rules": latencyRules},
	}
	return object{"apiVersion": 1, "groups": groups}, nil
}

func (p AlertProject) rule(id string, rule object) (object, error) {
	for k := range rule {
		if !slices.Contains([]string{"title", "severity", "for", "keep_firing_for", "source", "query", "baseline", "previous", "history", "window", "condition", "requires", "enabled", "threshold", "compare", "notification", "objective"}, k) {
			return nil, fmt.Errorf("unexpected key %s", k)
		}
	}
	title, severity, period := str(rule["title"]), str(rule["severity"]), str(rule["for"])
	delay, err := time.ParseDuration(period)
	if !slug.MatchString("a-"+id) || title == "" || (severity != "critical" && severity != "warning") || err != nil || delay < 0 {
		return nil, errors.New("provide a valid rule name, title, severity and pending duration")
	}
	if value, ok := rule["keep_firing_for"]; ok {
		d, err := time.ParseDuration(str(value))
		if err != nil || d < 0 {
			return nil, errors.New("keep_firing_for must be a nonnegative duration")
		}
	}
	enabled := true
	if v, ok := rule["enabled"]; ok {
		enabled, ok = v.(bool)
		if !ok {
			return nil, errors.New("enabled must be true or false")
		}
	}
	if feature := str(rule["requires"]); feature != "" {
		present := slices.Contains(p.Features, feature) || feature == "otel" && slices.Contains(p.Features, "traces")
		enabled = enabled && (present || feature == "storefront-probe" && p.HasStorefrontProbe ||
			feature == "browser" && len(p.BrowserJourneys) > 0)
	}
	objective := 0.0
	if value, ok := rule["objective"]; ok {
		objective, err = strconv.ParseFloat(fmt.Sprint(value), 64)
		if err != nil || math.IsNaN(objective) || math.IsInf(objective, 0) || objective <= 0 ||
			(id == "slo-burn" && objective >= 1) {
			return nil, errors.New("objective must be positive and finite, and below 1 for slo-burn")
		}
	}
	notification := str(rule["notification"])
	if notification == "" {
		notification = "incident"
	}
	if !slices.Contains([]string{"incident", "monitoring", "owner"}, notification) {
		return nil, errors.New("notification must be incident, monitoring or owner")
	}
	query, err := p.query(str(rule["query"]), str(rule["source"]) == "http", objective)
	if err != nil {
		return nil, err
	}
	if query == "" {
		return nil, errors.New("query is required")
	}
	kind, uid := "prometheus", p.MetricsUID
	switch str(rule["source"]) {
	case "", "metrics", "http":
	case "logs":
		kind, uid = "victoriametrics-logs-datasource", p.LogsUID
	default:
		return nil, errors.New("source must be metrics, http or logs")
	}
	window, previous := 300, 0
	for k, dest := range map[string]*int{"window": &window, "previous": &previous} {
		if value, ok := rule[k]; ok {
			n, err := strconv.Atoi(fmt.Sprint(value))
			if err != nil || n < 1 || n > 7*86400 {
				return nil, fmt.Errorf("%s must be seconds between 1 and 604800", k)
			}
			*dest = n
		}
	}
	queryData := func(ref, expr string, offset int) object {
		ds := object{"uid": uid, "type": kind}
		model := object{"datasource": ds, "refId": ref, "expr": expr}
		if kind == "prometheus" {
			model["instant"], model["range"] = true, false
		} else {
			model["queryType"] = "stats"
		}
		return object{"refId": ref, "datasourceUid": uid, "relativeTimeRange": object{"from": window + offset, "to": offset}, "model": model}
	}
	expression := str(rule["condition"])
	data := []object{queryData("A", query, 0)}
	offsets := []int{}
	if previous > 0 {
		offsets = append(offsets, previous)
	}
	if values, ok := rule["history"]; ok {
		items, valid := values.([]any)
		if !valid || len(items) == 0 || len(items) > 4 || previous > 0 {
			return nil, errors.New("history needs 1–4 offsets and cannot be combined with previous")
		}
		for _, value := range items {
			offset, err := strconv.Atoi(fmt.Sprint(value))
			if err != nil || offset < window || offset > 28*86400 || slices.Contains(offsets, offset) {
				return nil, errors.New("history offsets must be distinct and within window–28 days")
			}
			offsets = append(offsets, offset)
		}
	}
	conditionRef := "C"
	if len(offsets) > 0 {
		if expression == "" {
			return nil, errors.New("history or previous requires a comparison condition")
		}
		baseline := query
		if source := str(rule["baseline"]); source != "" {
			baseline, err = p.query(source, str(rule["source"]) == "http", objective)
			if err != nil {
				return nil, err
			}
		}
		for i, offset := range offsets {
			data = append(data, queryData(string(rune('B'+i)), baseline, offset))
		}
		if len(offsets) > 1 {
			conditionRef = string(rune('B' + len(offsets)))
		}
	}

	if expression == "" {
		threshold := 0.5
		if v, ok := rule["threshold"]; ok {
			threshold, err = strconv.ParseFloat(fmt.Sprint(v), 64)
			if err != nil || math.IsInf(threshold, 0) || math.IsNaN(threshold) {
				return nil, errors.New("threshold must be a finite number")
			}
		}
		comparison := ">"
		switch str(rule["compare"]) {
		case "", "gt":
		case "lt":
			comparison = "<"
		default:
			return nil, errors.New("compare must be gt or lt")
		}
		expression = fmt.Sprintf("$A %s %g", comparison, threshold)
	}
	data = append(data, object{"refId": conditionRef, "datasourceUid": "__expr__", "relativeTimeRange": object{"from": 0, "to": 0}, "model": object{"refId": conditionRef, "type": "math", "expression": expression, "datasource": object{"uid": "__expr__", "type": "__expr__"}}})
	sum := sha256.Sum256([]byte(p.Project + "/" + id))
	result := object{"uid": fmt.Sprintf("obs-%x", sum[:12]), "title": title, "for": period, "condition": conditionRef, "noDataState": "KeepLast", "execErrState": "KeepLast", "isPaused": !enabled, "data": data, "labels": object{"project": p.Project, "environment": p.Environment, "severity": severity, "alert_template": id, "managed_by": "observability"}, "annotations": object{"summary": title}}
	if recovery := str(rule["keep_firing_for"]); recovery != "" {
		result["keepFiringFor"] = recovery
	}
	obj(result["labels"])["notification"] = notification
	return result, nil
}

func InstallAlerts(root, bundle, project string) error {
	if !slug.MatchString(project) {
		return errors.New("invalid project slug")
	}
	path := filepath.Join(bundle, AlertsFile)
	rules, err := configfile.Read(path)
	if err != nil {
		return err
	}
	groups := list(rules["groups"])
	if len(groups) == 0 {
		return errors.New("alert provisioning file does not match the project")
	}
	for _, group := range groups {
		if str(obj(group)["folder"]) != "Alerts · "+project {
			return errors.New("alert provisioning file does not match the project")
		}
		// Bundles created before central error monitoring still contain Error.
		for _, raw := range list(obj(group)["rules"]) {
			rule := obj(raw)
			if rule["execErrState"] == "Error" && obj(rule["labels"])["managed_by"] == "observability" {
				rule["execErrState"] = "KeepLast"
			}
		}
	}
	if _, err := InstallCentralAlerts(root); err != nil {
		return err
	}
	directory := filepath.Join(root, "config/grafana-central/provisioning/alerting")
	destination := filepath.Join(directory, project+".json")
	old, err := configfile.Read(destination)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		active := map[string]bool{}
		for _, g := range groups {
			for _, r := range list(obj(g)["rules"]) {
				active[str(obj(r)["uid"])] = true
			}
		}
		previous := map[string]bool{}
		for _, g := range list(old["groups"]) {
			for _, r := range list(obj(g)["rules"]) {
				previous[str(obj(r)["uid"])] = true
			}
		}
		for _, r := range list(old["deleteRules"]) {
			previous[str(obj(r)["uid"])] = true
		}
		deleteRules := []object{}
		for uid := range previous {
			if strings.HasPrefix(uid, "obs-") && !active[uid] {
				deleteRules = append(deleteRules, object{"orgId": 1, "uid": uid})
			}
		}
		if len(deleteRules) > 0 {
			sort.Slice(deleteRules, func(i, j int) bool { return str(deleteRules[i]["uid"]) < str(deleteRules[j]["uid"]) })
			rules["deleteRules"] = deleteRules
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "config/grafana/alerting/slack-template.yaml"))
	if err != nil {
		return err
	}
	if err = configfile.Write(filepath.Join(directory, "observability-slack.yaml"), data, 0644); err != nil {
		return err
	}
	return configfile.JSON(destination, rules, 0644)
}

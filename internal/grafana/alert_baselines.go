package grafana

import (
	"fmt"
	"strings"
)

func atOffset(window, offset string) string {
	if offset != "" {
		return "[" + window + "] offset " + offset
	}
	return "[" + window + "]"
}

func totalRequests(selector, window, offset string) string {
	return "sum(increase(" + selector + atOffset(window, offset) + "))"
}

func (p queryScope) routeP95(window, offset string) string {
	rangeSelector := atOffset(window, offset)
	// p95 needs at least twenty observations for the upper 5% to have a sample.
	return "(histogram_quantile(0.95, sum by (le, magento_route) (increase(" + p.Buckets + rangeSelector +
		"))) and on(magento_route) sum by (magento_route) (increase(" + p.RouteCount + rangeSelector + ")) >= 20)"
}

func (p queryScope) rejectShare(window, offset string) string {
	return "((" + totalRequests(p.HTTPRejected, window, offset) + " or vector(0)) / (" +
		totalRequests(p.HTTPCount, window, offset) + " > 0))"
}

// Compare equally sized windows at the same weekday and UTC time. Keep the
// labels of the original signal, such as the Magento route. When history is
// missing, wait for two usable weeks before classifying a change.
func (p queryScope) seasonal(signal, window string) (string, error) {
	var query func(string, string) string
	switch signal {
	case "requests":
		query = func(window, offset string) string { return totalRequests(p.HTTPCount, window, offset) }
	case "rejections":
		query = p.rejectShare
	case "p95":
		query = p.routeP95
	case "fpm":
		query = func(window, offset string) string {
			return "avg(avg_over_time(phpfpm_listen_queue{" + p.Scope + "}" + atOffset(window, offset) + "))"
		}
	default:
		return "", fmt.Errorf("unknown seasonal baseline %q", signal)
	}
	samples := weeklySamples(query, window)
	return "(quantile without(history_week) (0.5, " + samples + ") and (count without(history_week) (" + samples + ") >= 2))", nil
}

func (p queryScope) weeklyP95Mean(window string) string {
	samples := weeklySamples(p.routeP95, window)
	return "(avg without(history_week) (" + samples + ") and (count without(history_week) (" + samples + ") >= 2))"
}

func weeklySamples(query func(string, string) string, window string) string {
	children := []string{}
	for _, offset := range []string{"7d", "14d", "21d"} {
		children = append(children, "label_set("+query(window, offset)+`, "history_week", "`+offset+`")`)
	}
	return "(" + strings.Join(children, " or ") + ")"
}

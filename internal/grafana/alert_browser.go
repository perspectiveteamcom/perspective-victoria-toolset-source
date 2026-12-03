package grafana

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"victoria/internal/configfile"
)

func (p *AlertProject) LoadBrowserConfig(path string) error {
	config, err := configfile.Read(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	interval, err := strconv.Atoi(fmt.Sprint(config["intervalSeconds"]))
	if err != nil || interval <= 0 || interval > 86400 {
		return fmt.Errorf("%s: intervalSeconds must be between 1 and 86400", path)
	}
	p.BrowserInterval = interval
	for _, entry := range list(config["journeys"]) {
		name := str(obj(entry)["name"])
		if name == "" {
			return fmt.Errorf("%s: browser journey needs a name", path)
		}
		p.BrowserJourneys = append(p.BrowserJourneys, name)
	}
	return nil
}

func expectedSeries(label string, values []string) string {
	series := make([]string, 0, len(values))
	for _, value := range values {
		series = append(series, `label_set(vector(1), `+strconv.Quote(label)+", "+strconv.Quote(value)+")")
	}
	if len(series) == 0 {
		return "(vector(0) > 0)"
	}
	return "(" + strings.Join(series, " or ") + ")"
}

func (p queryScope) browser(signal string) (string, error) {
	if len(p.BrowserJourneys) == 0 || p.BrowserInterval <= 0 {
		return "(vector(0) > 0)", nil
	}
	var names []string
	for _, journey := range p.BrowserJourneys {
		names = append(names, regexp.QuoteMeta(journey))
	}
	scope := `{synthetic_verification="false",project=` + p.Project +
		`,synthetic_journey=~` + strconv.Quote(strings.Join(names, "|")) + "}"
	read := func(metric, window string) string {
		return "max by(synthetic_journey) (last_over_time(synthetic_browser_" + metric + scope + "[" + window + "]))"
	}
	inventory := expectedSeries("synthetic_journey", p.BrowserJourneys)
	run := read("last_run_seconds", fmt.Sprintf("%ds", 3*p.BrowserInterval))
	if signal == "missing" {
		return fmt.Sprintf("((time() - %s) > bool %d) or %s", run, 3*p.BrowserInterval, inventory), nil
	}
	window := fmt.Sprintf("[%ds]", 5*p.BrowserInterval/2)
	status := "synthetic_browser_http_status_code" + scope + window
	rejected := "(share_eq_over_time(" + status + ", 401) + share_eq_over_time(" + status +
		", 403) + share_eq_over_time(" + status + ", 429))"
	distinct := fmt.Sprintf(
		"max by(synthetic_journey) ((count_over_time(synthetic_browser_last_run_seconds%s%s) >= 2) and (distinct_over_time(synthetic_browser_last_run_seconds%s%s) >= 2)) and (time() - %s < %d)",
		scope, window, scope, window, run, 3*p.BrowserInterval/2)
	currentStatus := read("http_status_code", fmt.Sprintf("%ds", 3*p.BrowserInterval/2))
	switch signal {
	case "access":
		return "(" + currentStatus + " and (max by(synthetic_journey) (" + rejected + ") == 1) and " +
			distinct + ") or (0 * " + inventory + ")", nil
	case "failure":
		success := "synthetic_browser_success_ratio" + scope + window
		failed := "(max by(synthetic_journey) (max_over_time(" + success + ")) == bool 0)"
		return "(" + failed + " and (max by(synthetic_journey) (" + rejected + ") == 0) and " +
			distinct + ") or (0 * " + inventory + ")", nil
	default:
		return "", fmt.Errorf("unknown browser signal %q", signal)
	}
}

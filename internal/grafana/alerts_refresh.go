package grafana

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"victoria/internal/configfile"
)

// RefreshAlerts regenerates a project's rules without changing its agents.
func RefreshAlerts(root, bundle string, install bool) error {
	central := filepath.Join(bundle, "central")
	meta, err := configfile.Read(filepath.Join(bundle, "agent/deployment.json"))
	if err != nil {
		return err
	}
	sourcePath := filepath.Join(central, "datasources.yml")
	sources, err := configfile.Read(sourcePath)
	if err != nil {
		return err
	}
	p := AlertProject{Project: str(meta["project"]), Environment: str(meta["environment"])}
	if err := p.LoadBrowserConfig(filepath.Join(central, "synthetic.json")); err != nil {
		return err
	}
	var metrics object
	for _, v := range list(meta["features"]) {
		p.Features = append(p.Features, str(v))
	}
	for _, v := range list(sources["datasources"]) {
		source := obj(v)
		switch source["type"] {
		case "prometheus":
			if uid := str(source["uid"]); uid != "" && !strings.HasSuffix(uid, "-health") {
				metrics, p.MetricsUID = source, uid
			}
		case "victoriametrics-logs-datasource":
			p.LogsUID = str(source["uid"])
		}
	}
	var health object
	if metrics != nil {
		health, err = ServiceMetricsSource(metrics)
		if err != nil {
			return err
		}
		p.ServiceMetricsUID = str(health["uid"])
	}
	if probe, err := configfile.Read(filepath.Join(central, "scrape-storefront.yml")); err == nil {
		p.HasStorefrontProbe = true
		for _, rawJob := range list(probe["scrape_configs"]) {
			job := obj(rawJob)
			if str(job["job_name"]) != "observability-storefront" {
				continue
			}
			for _, group := range list(job["static_configs"]) {
				for _, target := range list(obj(group)["targets"]) {
					if url := str(target); url != "" {
						p.StorefrontTargets = append(p.StorefrontTargets, url)
					}
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	rules, err := RenderAlerts(root, p)
	if err != nil {
		return err
	}
	if refreshMetricsSources(sources, health) {
		if err = configfile.JSON(sourcePath, sources, 0644); err != nil {
			return err
		}
	}
	path := filepath.Join(central, AlertsFile)
	if err = configfile.JSON(path, rules, 0644); err != nil {
		return err
	}
	fmt.Println(path)
	if install {
		sourcePath = filepath.Join(root, "config/grafana-central/provisioning/datasources", p.Project+".yml")
		if installed, err := configfile.Read(sourcePath); err == nil {
			if refreshMetricsSources(installed, health) {
				if err = configfile.JSON(sourcePath, installed, 0644); err != nil {
					return err
				}
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		return InstallAlerts(root, central, p.Project)
	}
	return nil
}

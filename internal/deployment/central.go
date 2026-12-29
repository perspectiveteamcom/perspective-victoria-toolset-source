package deployment

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
	"victoria/internal/grafana"
)

type object = configfile.Object

func Central(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: observability render-central")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	source, err := configfile.Read(filepath.Join(root, "config/service-templates.yaml"))
	if err != nil {
		return err
	}
	templates, ok := source["services"].(object)
	if !ok {
		return errors.New("missing service templates")
	}
	services := object{}
	for _, name := range strings.Fields("vmstorage vminsert vmselect victorialogs victoriatraces pyroscope vmauth grafana grafana-server vmalert alertmanager alert-sink node-exporter vmagent") {
		service, ok := templates[name].(object)
		if !ok {
			return fmt.Errorf("missing template for %s", name)
		}
		services[name] = service
	}
	agent := services["vmagent"].(object)
	agent["networks"] = []string{"backend"}
	mounts, ok := agent["volumes"].([]any)
	if !ok || len(mounts) == 0 {
		return errors.New("missing vmagent scrape mount")
	}
	mounts[0] = "./config/scrape-central.json:/etc/vmagent/scrape.yml:ro"
	services["grafana-server"].(object)["volumes"] = []any{"grafana:/var/lib/grafana", "./config/grafana-central/provisioning:/etc/grafana/provisioning:ro", "./config/grafana-central/dashboards:/var/lib/grafana/dashboards:ro"}
	services["vmalert"].(object)["volumes"] = []any{"./config/central-alerts.yml:/etc/vmalert/alerts.yml:ro"}
	volumes := object{}
	defs, ok := source["volumes"].(object)
	if !ok {
		return errors.New("missing volume definitions")
	}
	for _, v := range services {
		mounts, _ := v.(object)["volumes"].([]any)
		for _, mount := range mounts {
			s, ok := mount.(string)
			if !ok || s == "" || strings.ContainsRune("./$", rune(s[0])) {
				continue
			}
			name, _, _ := strings.Cut(s, ":")
			def, ok := defs[name]
			if !ok {
				return fmt.Errorf("missing named volume %s", name)
			}
			volumes[name] = def
		}
	}
	if err = operations(root); err != nil {
		return err
	}
	targets := strings.Fields("vmstorage:8482 vminsert:8480 vmselect:8481 victorialogs:9428 victoriatraces:10428 pyroscope:4040 vmagent:8429 vmauth:8427 vmalert:8880 alertmanager:9093 node-exporter:9100")
	scrape := object{"global": object{"scrape_interval": "15s", "external_labels": object{"project": "observability", "environment": "central"}}, "scrape_configs": []object{{"job_name": "central", "static_configs": []object{{"targets": targets}}}}}
	if err = configfile.JSON(filepath.Join(root, "config/scrape-central.json"), scrape, 0644); err != nil {
		return err
	}
	if _, err = grafana.InstallCentralAlerts(root); err != nil {
		return err
	}
	config := object{"name": "victoria-central", "services": services, "networks": object{"backend": object{}}, "volumes": volumes}
	data, err := configfile.MarshalYAML(config)
	if err != nil {
		return err
	}
	if err = configfile.Write(filepath.Join(root, "compose.central.yaml"), data, 0644); err != nil {
		return err
	}
	fmt.Println("Rendered compose.central.yaml.")
	return nil
}
func operations(root string) error {
	base := filepath.Join(root, "config/grafana")
	dest := filepath.Join(root, "config/grafana-central")
	if err := os.MkdirAll(filepath.Join(dest, "dashboards"), 0755); err != nil {
		return err
	}
	sources, err := configfile.Read(filepath.Join(base, "provisioning/datasources/default.yml"))
	if err != nil {
		return err
	}
	repl := strings.NewReplacer("${PROJECT_LABEL}", "Operations", "${DATASOURCE_PREFIX}", "operations", "OBSERVABILITY_READ_PROJECT", "OBSERVABILITY_READ_OPERATIONS")
	configfile.ReplaceStrings(sources, repl.Replace)
	entries, ok := sources["datasources"].([]any)
	if !ok {
		return errors.New("invalid operations datasources")
	}
	for _, v := range entries {
		source, ok := v.(object)
		if !ok {
			return errors.New("invalid datasource definition")
		}
		grafana.ConfigureSource(source)
	}
	if err = configfile.JSON(filepath.Join(dest, "provisioning/datasources/operations.yml"), sources, 0644); err != nil {
		return err
	}
	provider, err := configfile.Read(filepath.Join(base, "provisioning/dashboards/default.yml"))
	if err != nil {
		return err
	}
	if err = configfile.JSON(filepath.Join(dest, "provisioning/dashboards/default.yml"), provider, 0644); err != nil {
		return err
	}
	return grafana.InstallOperationsDashboards(root)
}

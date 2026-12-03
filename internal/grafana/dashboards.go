package grafana

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
)

var slug = regexp.MustCompile("^[a-z][a-z0-9-]{1,47}$")
var kinds = []string{"overview", "frontend"}

func title(kind string) string {
	if kind == "overview" {
		return "Overview"
	}
	return "Frontend"
}

func Render(root, project, label, uidPrefix, sourcePrefix string) (map[string]object, error) {
	repl := strings.NewReplacer("${PROJECT_SLUG}", project, "${PROJECT_LABEL}", label, "${DASHBOARD_PREFIX}", uidPrefix, "${DATASOURCE_PREFIX}", sourcePrefix)
	dashboards := make(map[string]object)
	for _, kind := range kinds {
		dashboard, err := configfile.Read(filepath.Join(root, "config/grafana/dashboards", kind+".json"))
		if err != nil {
			return nil, err
		}
		configfile.ReplaceStrings(dashboard, repl.Replace)
		dashboards[kind] = dashboard
	}
	return dashboards, nil
}
func Install(root, bundle, project string) error {
	if !slug.MatchString(project) {
		return errors.New("invalid project slug")
	}
	if err := Organize(root); err != nil {
		return err
	}
	directory := filepath.Join(root, "config/grafana-central/dashboards", project)
	sources, err := configfile.Read(filepath.Join(bundle, "datasources.yml"))
	if err != nil {
		return err
	}
	prefix := project
	for _, v := range list(sources["datasources"]) {
		src := obj(v)
		if src["type"] == "jaeger" {
			prefix = strings.TrimSuffix(str(src["uid"]), "-traces")
			break
		}
	}
	replacements := []string{}
	dashboards := map[string]object{}
	for i, kind := range kinds {
		name := []string{"dashboard.json", "frontend-dashboard.json"}[i]
		dashboard, err := configfile.Read(filepath.Join(bundle, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		ConfigureNavigation(dashboard, prefix)
		old, err := configfile.Read(filepath.Join(directory, kind+".json"))
		if err == nil {
			newUID, oldUID := str(dashboard["uid"]), str(old["uid"])
			if newUID == "" || oldUID == "" {
				return errors.New("dashboard missing UID")
			}
			replacements = append(replacements, newUID, oldUID)
		} else if !os.IsNotExist(err) {
			return err
		}
		dashboard["title"] = title(kind)
		dashboards[kind] = dashboard
	}
	repl := strings.NewReplacer(replacements...)
	for kind, d := range dashboards {
		configfile.ReplaceStrings(d, repl.Replace)
		if err = saveDashboard(filepath.Join(directory, kind+".json"), d); err != nil {
			return err
		}
	}
	if _, err = os.Stat(filepath.Join(bundle, AlertsFile)); err == nil {
		if err = InstallAlerts(root, bundle, project); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err = os.Remove(filepath.Join(directory, "jaeger.json")); os.IsNotExist(err) {
		return nil
	}
	return err
}
func Run(args []string) error {
	f := flag.NewFlagSet("dashboards", flag.ContinueOnError)
	organize := f.Bool("organize", false, "group installed dashboards by project")
	install := f.String("install", "", "project central bundle directory")
	project := f.String("project", "", "project slug")
	label := f.String("label", "", "display label")
	output := f.String("output", "", "new dashboard directory")
	provider := f.String("tracing-provider", "otel", "otel or none")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || (*provider != "otel" && *provider != "none") {
		return errors.New("invalid dashboard arguments")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	if *organize {
		return Organize(root)
	}
	if *install != "" {
		return Install(root, *install, *project)
	}
	if *project == "" || *output == "" {
		return errors.New("rendering requires --project and --output")
	}
	if *label == "" {
		*label = *project
	}
	dashboards, err := Render(root, *project, *label, *project, *project)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(*output, 0755); err != nil {
		return err
	}
	var created []string
	complete := false
	defer func() {
		if !complete {
			for _, path := range created {
				os.Remove(path)
			}
		}
	}()
	for _, kind := range kinds {
		path := filepath.Join(*output, kind+".json")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		created = append(created, path)
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		if err = errors.Join(enc.Encode(dashboards[kind]), f.Close()); err != nil {
			return err
		}
	}
	complete = true
	for _, path := range created {
		fmt.Println("Generated", path)
	}
	return nil
}

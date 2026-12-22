package grafana

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
	"victoria/internal/jaeger"
	"victoria/internal/tenant"
)

type upgrade struct {
	root, backup string
	readVars     map[string]bool
	prefixes     map[string]string
}

func Upgrade(args []string) error {
	if len(args) > 0 {
		return errors.New("usage: observability setup-jaeger")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	if err = jaeger.Run(nil); err != nil {
		return err
	}
	if err = tenant.Metadata(nil); err != nil {
		return err
	}
	u := upgrade{root: root, backup: filepath.Join(root, ".local/upgrades", "jaeger-"+time.Now().UTC().Format("20060102T150405.000000000Z")), readVars: map[string]bool{}, prefixes: map[string]string{}}
	if err = u.compose(); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(root, "config/grafana-central/provisioning/datasources/*.y*ml"))
	if err != nil {
		return err
	}
	var panels []string
	central := filepath.Join(root, "config/grafana-central/dashboards")
	if err = walkFiles(central, func(path string) error {
		if strings.HasSuffix(path, ".json") {
			panels = append(panels, path)
		}
		return nil
	}); err != nil {
		return err
	}
	if err = walkFiles(filepath.Join(root, "projects"), func(path string) error {
		if filepath.Base(filepath.Dir(path)) != "central" {
			return nil
		}
		switch name := filepath.Base(path); {
		case name == "compose.yaml":
			return u.overlay(path)
		case name == "datasources.yml":
			files = append(files, path)
		case strings.HasSuffix(name, "dashboard.json"):
			panels = append(panels, path)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, path := range files {
		if err = u.source(path); err != nil {
			return err
		}
	}
	for _, path := range panels {
		if err = u.dashboard(path); err != nil {
			return err
		}
	}
	if err = Organize(root); err != nil {
		return err
	}
	fmt.Println("Standalone Logs and Traces navigation ready. Backups:", u.backup)
	fmt.Println("Apply with the shell manager (Logs / Traces viewers menu).")
	return nil
}

func walkFiles(root string, visit func(string) error) error {
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		return visit(path)
	})
}

func (u upgrade) preserve(path string, data []byte) error {
	rel, err := filepath.Rel(u.root, path)
	if err != nil {
		return err
	}
	return configfile.Write(filepath.Join(u.backup, rel), data, 0600)
}
func (u upgrade) save(path string, d object) error {
	var data []byte
	var err error
	if filepath.Ext(path) == ".json" {
		data, err = json.MarshalIndent(d, "", "  ")
		data = append(data, '\n')
	} else {
		data, err = configfile.MarshalYAML(d)
	}
	if err != nil {
		return err
	}
	original, err := os.ReadFile(path)
	if err == nil {
		if bytes.Equal(original, data) {
			return nil
		}
		if err = u.preserve(path, original); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return configfile.Write(path, data, u.mode(path))
}
func (u upgrade) mode(path string) os.FileMode {
	if strings.HasPrefix(path, filepath.Join(u.root, "projects")+string(os.PathSeparator)) {
		return 0600
	}
	return 0644
}
func readCompose(path string) (object, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var document object
	err = yaml.Unmarshal(data, &document)
	return document, err
}
func (u upgrade) compose() error {
	path := filepath.Join(u.root, "compose.central.yaml")
	d, err := readCompose(path)
	if err != nil {
		return err
	}
	templates, err := configfile.Read(filepath.Join(u.root, "config/service-templates.yaml"))
	if err != nil {
		return err
	}
	services := obj(d["services"])
	if services == nil {
		return errors.New("missing central services")
	}
	if services["grafana-server"] == nil {
		services["grafana-server"] = services["grafana"]
		delete(services, "grafana")
	}
	server := obj(services["grafana-server"])
	if server == nil {
		return errors.New("missing Grafana service")
	}
	if services["grafana"] == nil {
		services["grafana"] = obj(templates["services"])["grafana"]
	}
	proxy := obj(services["grafana"])
	if proxy == nil {
		return errors.New("missing Grafana proxy template")
	}
	if ports, ok := server["ports"]; ok {
		proxy["ports"] = ports
		delete(server, "ports")
	}
	env := ensure(server, "environment")
	const key = "GF_PLUGINS_ALLOW_LOADING_UNSIGNED_PLUGINS"
	var plugins []string
	for _, v := range strings.Split(str(env[key]), ",") {
		if v != "" && v != "jaegertracing-jaeger-panel" && !slices.Contains(plugins, v) {
			plugins = append(plugins, v)
		}
	}
	slices.Sort(plugins)
	if len(plugins) > 0 {
		env[key] = strings.Join(plugins, ",")
	} else {
		delete(env, key)
	}
	if _, ok := env["GF_SERVER_ROOT_URL"]; !ok {
		env["GF_SERVER_ROOT_URL"] = "${GRAFANA_ROOT_URL:-http://localhost:3000/}"
	}
	for k := range env {
		u.readVars[k] = true
	}
	server["volumes"] = slices.DeleteFunc(list(server["volumes"]), func(v any) bool { return strings.Contains(str(v), "/plugins/jaegertracing-jaeger-panel:") })
	mounts := slices.DeleteFunc(list(proxy["volumes"]), func(v any) bool { return strings.Contains(str(v), ":/usr/share/observability-viewers:") })
	proxy["volumes"] = append(mounts, "./central/viewers:/usr/share/observability-viewers:ro")
	return u.save(path, d)
}
func (u upgrade) overlay(path string) error {
	d, err := readCompose(path)
	if err != nil {
		return err
	}
	services := obj(d["services"])
	if override, ok := services["grafana"]; ok {
		if _, conflict := services["grafana-server"]; conflict {
			return fmt.Errorf("ambiguous Grafana overrides: %s", path)
		}
		services["grafana-server"] = override
		delete(services, "grafana")
		if err = u.save(path, d); err != nil {
			return err
		}
	}
	for k := range obj(obj(services["grafana-server"])["environment"]) {
		u.readVars[k] = true
	}
	return nil
}

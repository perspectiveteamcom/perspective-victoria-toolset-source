package manager

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"victoria/internal/configfile"
	"victoria/internal/deployment"
	"victoria/internal/grafana"
	"victoria/internal/tenant"
)

type sharedMonitoring struct {
	composeFile, configFile, inputFile string
	legacyPrefixes                     []string
	render                             func(string, []string) error
}

var sharedServices = []sharedMonitoring{
	{deployment.SharedStorefrontCompose, deployment.SharedStorefrontConfig, "scrape-storefront.yml",
		[]string{"storefront-probe-", "storefront-vmagent-"}, deployment.WriteSharedStorefront},
	{deployment.SharedProjectAlertsCompose, deployment.SharedProjectAlertsConfig, "alerts.yml",
		[]string{"vmalert-"}, deployment.WriteSharedProjectAlerts},
	{deployment.SharedSyntheticCompose, deployment.SharedSyntheticConfig, "synthetic.json",
		[]string{"synthetic-"}, deployment.WriteSharedSynthetic},
}

type compose struct {
	m                  *manager
	project            string
	files              []string
	sharedFiles        []string
	alertScrapeChanged bool
}

func (c compose) cmd(args ...string) *exec.Cmd {
	a := []string{"docker", "compose", "--project-directory", c.m.root, "--env-file", filepath.Join(c.m.root, ".env"), "--project-name", c.project}
	for _, file := range c.files {
		a = append(a, "-f", file)
	}
	for _, file := range c.sharedFiles {
		a = append(a, "-f", file)
	}
	cmd := c.m.command(append(a, args...)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		k, _, _ := strings.Cut(v, "=")
		return slices.Contains([]string{"COMPOSE_FILE", "COMPOSE_PROJECT_NAME", "COMPOSE_PROFILES", "COMPOSE_ENV_FILES"}, k)
	})
	return cmd
}
func (c compose) reloadAuth() error {
	return run(c.cmd("exec", "-T", "vmauth", "/bin/sh", "-c", "kill -HUP 1"))
}

func (m *manager) prepareCompose() (compose, error) {
	c := compose{m: m}
	if _, err := output(m.command("docker", "compose", "version")); err != nil {
		return c, err
	}
	data, err := os.ReadFile(filepath.Join(m.root, ".env"))
	if err != nil {
		return c, err
	}
	base, err := configfile.Read(filepath.Join(m.root, "compose.central.yaml"))
	if err != nil {
		return c, err
	}
	c.project, _ = base["name"].(string)
	if c.project == "" {
		c.project = "victoria-central"
	}
	paths := []string{"compose.central.yaml"}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), "\"'")
		switch k {
		case "COMPOSE_FILE":
			paths = strings.Split(v, ":")
		case "COMPOSE_PROJECT_NAME":
			if v != "" {
				c.project = v
			}
		}
	}
	// Even if the manager has a saved file list, reject .env pointers to a
	// different installation before changing anything.
	resolve := func(path string) (string, error) {
		if !filepath.IsAbs(path) {
			path = filepath.Join(m.root, path)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			path = resolved
		} else if !os.IsNotExist(err) {
			return "", err
		}
		rel, err := filepath.Rel(m.root, path)
		if err != nil || !filepath.IsLocal(rel) {
			return "", errors.New("цей checkout посилається на іншу інсталяцію. Запустіть майстер з її каталогу")
		}
		return filepath.Clean(path), nil
	}
	for _, path := range paths {
		if _, err = resolve(path); err != nil {
			return c, err
		}
	}
	state, err := os.ReadFile(filepath.Join(m.state, "compose-files"))
	if err == nil {
		paths = strings.Split(strings.TrimSuffix(string(state), "\n"), "\n")
	} else if !os.IsNotExist(err) {
		return c, err
	}
	for _, path := range paths {
		path, err = resolve(path)
		if err != nil {
			return c, err
		}
		st, err := os.Stat(path)
		if err != nil {
			return c, err
		}
		if !st.Mode().IsRegular() {
			return c, fmt.Errorf("некоректний Compose-файл: %s", path)
		}
		c.files = append(c.files, path)
	}
	c.loadSharedFiles()
	return c, nil
}

func (c *compose) loadSharedFiles() {
	c.sharedFiles = nil
	for _, shared := range sharedServices {
		base := filepath.Join(c.m.root, shared.composeFile)
		config := filepath.Join(c.m.root, shared.configFile)
		if exists(base) && exists(config) {
			c.sharedFiles = append(c.sharedFiles, base, config)
		}
	}
}

func (c *compose) syncSharedMonitoring() error {
	projects := map[string]configfile.Object{}
	for _, file := range c.files {
		bundle := filepath.Dir(filepath.Dir(file))
		if !exists(filepath.Join(bundle, "agent/deployment.json")) {
			continue
		}
		document, err := configfile.Read(file)
		if err != nil {
			return err
		}
		services, _ := document["services"].(configfile.Object)
		projects[bundle] = services
	}
	for _, shared := range sharedServices {
		if !exists(filepath.Join(c.m.root, shared.composeFile)) {
			continue
		}
		var bundles []string
		for bundle, services := range projects {
			if !exists(filepath.Join(bundle, "central", shared.inputFile)) {
				continue
			}
			legacy := false
			for service := range services {
				if slices.ContainsFunc(shared.legacyPrefixes, func(prefix string) bool { return strings.HasPrefix(service, prefix) }) {
					legacy = true
					break
				}
			}
			if !legacy {
				bundles = append(bundles, bundle)
			}
		}
		slices.Sort(bundles)
		if len(bundles) > 0 || exists(filepath.Join(c.m.root, shared.configFile)) {
			if err := shared.render(c.m.root, bundles); err != nil {
				return err
			}
		}
	}
	c.loadSharedFiles()
	changed, err := grafana.InstallCentralAlerts(c.m.root)
	if err != nil || !changed {
		return err
	}
	// A new container will already see the updated bind mount at first start.
	id, err := output(c.cmd("ps", "-q", "vmagent"))
	c.alertScrapeChanged = id != ""
	return err
}

func (c compose) restartMonitoring() error {
	if c.alertScrapeChanged {
		return run(c.cmd("restart", "vmagent", "grafana-server"))
	}
	return run(c.cmd("restart", "grafana-server"))
}

func (c compose) stopLegacy() error {
	id, err := output(c.cmd("ps", "-q", "grafana"))
	if err != nil || id == "" {
		return err
	}
	what, err := output(c.m.command("docker", "inspect", "--format", `{{range .Mounts}}{{if eq .Destination "/var/lib/grafana"}}application{{end}}{{end}}`, id))
	if err != nil {
		return err
	}
	if what == "application" {
		fmt.Println("Міграція Grafana: зупиняємо попередній контейнер.")
		return run(c.m.command("docker", "stop", id))
	}
	return nil
}
func (m *manager) directories() error {
	for _, name := range []string{"", "provisioning", "provisioning/datasources", "provisioning/dashboards", "dashboards"} {
		dir := filepath.Join(m.root, "config/grafana-central", name)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0755); err != nil {
			return err
		}
	}
	return nil
}
func (m *manager) centralSetup() error {
	if _, err := output(m.command("docker", "compose", "version")); err != nil {
		return err
	}
	fmt.Println("Центральний стек у", m.root)
	if !m.yes("Підготувати файли й запустити цей стек?", false) {
		return nil
	}
	base := filepath.Join(m.root, "compose.central.yaml")
	if exists(base) && exists(filepath.Join(m.root, ".env")) {
		if _, err := m.prepareCompose(); err != nil {
			return err
		}
	}
	if err := tenant.Init(nil); err != nil {
		return err
	}
	if !exists(base) {
		if err := deployment.Central(nil); err != nil {
			return err
		}
	}
	if err := m.directories(); err != nil {
		return err
	}
	if err := grafana.Upgrade(nil); err != nil {
		return err
	}
	c, err := m.prepareCompose()
	if err != nil {
		return err
	}
	if err = c.syncSharedMonitoring(); err != nil {
		return err
	}
	if err = run(c.cmd("config", "--quiet")); err != nil {
		return err
	}
	if err = c.stopLegacy(); err != nil {
		return err
	}
	if err = run(c.cmd("up", "-d")); err != nil {
		return err
	}
	if c.alertScrapeChanged {
		if err = c.restartMonitoring(); err != nil {
			return err
		}
	}
	if err = c.reloadAuth(); err != nil {
		return err
	}
	if err = run(c.cmd("ps")); err != nil {
		return err
	}
	fmt.Println("Далі налаштуйте HTTPS endpoint через головне меню.")
	return nil
}
func (m *manager) viewers() error {
	c, err := m.prepareCompose()
	if err != nil {
		return err
	}
	fmt.Println("Посилання Logs → VictoriaLogs і Traces → Jaeger UI буде оновлено. Grafana перезапуститься.")
	if !m.yes("Встановити / оновити переглядачі Logs / Traces?", false) {
		return nil
	}
	if err = grafana.Upgrade(nil); err != nil {
		return err
	}
	if err = run(c.cmd("config", "--quiet")); err != nil {
		return err
	}
	if err = c.stopLegacy(); err != nil {
		return err
	}
	if err = run(c.cmd("up", "-d", "--no-deps", "--force-recreate", "grafana-server", "grafana")); err != nil {
		return err
	}
	if err = c.reloadAuth(); err != nil {
		return err
	}
	return run(c.cmd("ps", "grafana-server", "grafana"))
}
func (m *manager) status(logs bool) error {
	c, err := m.prepareCompose()
	if err != nil {
		return err
	}
	if !logs {
		return run(c.cmd("ps"))
	}
	data, err := output(c.cmd("config", "--services"))
	if err != nil {
		return err
	}
	names := strings.Fields(data)
	i := m.menu("Журнали: останні 100 рядків за 30 хвилин", 1, names...)
	if i == 0 {
		return nil
	}
	return run(c.cmd("logs", "--since", "30m", "--tail", "100", names[i-1]))
}
func (m *manager) doctor() error {
	fmt.Println("Каталог інсталяції:", m.root)
	if err := run(m.command("docker", "compose", "version")); err != nil {
		return err
	}
	if err := run(m.command("docker", "info", "--format", "Docker server: {{.ServerVersion}}")); err != nil {
		return err
	}
	if exists(filepath.Join(m.root, ".env")) && exists(filepath.Join(m.root, "compose.central.yaml")) {
		c, err := m.prepareCompose()
		if err != nil {
			return err
		}
		if err = run(c.cmd("config", "--quiet")); err != nil {
			return err
		}
		fmt.Println("Compose: OK")
	}
	return nil
}

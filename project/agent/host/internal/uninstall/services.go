package uninstall

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const unitsRoot = "/etc/systemd/system"

var serviceName = regexp.MustCompile(`^[A-Za-z0-9_@.-]+\.service$`)

func (i *inventory) services() {
	prefix := "observability-" + i.project + "-"
	agent := i.value("agent_root")
	for _, component := range strings.Fields("collector vmagent rum profiles node redis mysql fpm opensearch blackbox") {
		name := prefix + component + ".service"
		present := exists(filepath.Join(unitsRoot, name))
		if agent != "" {
			for _, dir := range []string{"systemd", "exporters"} {
				if _, err := os.Lstat(filepath.Join(agent, dir, name)); err == nil {
					present = true
				}
			}
		}
		if present {
			i.units = append(i.units, name)
		}
	}
	slices.Sort(i.units)
	for _, u := range i.units {
		i.items = append(i.items, record(filepath.Join(unitsRoot, u), "Systemd unit агента цього проєкту"))
	}
	private := filepath.Join(unitsRoot, prefix+"php.service")
	candidates, _ := filepath.Glob(filepath.Join(unitsRoot, prefix+"php-*.service"))
	generations := []string{}
	pattern := regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + `php-g[0-9a-f]{12}\.service$`)
	for _, p := range candidates {
		if pattern.MatchString(filepath.Base(p)) {
			generations = append(generations, p)
		}
	}
	if exists(private) || len(generations) > 0 || agent != "" && exists(filepath.Join(agent, "active-isolated-fpm.json")) {
		for _, p := range append([]string{private}, generations...) {
			i.application = append(i.application, record(p, "FPM магазину: зупиняти лише після переведення FastCGI на перевірений інший runtime"))
		}
		if agent != "" {
			for _, item := range [][2]string{{"php-runtime", "Приватні PHP ini, extensions і environment; потрібні активним FPM/CLI/consumers"}, {"active-isolated-fpm.json", "Receipt активного FPM; вміст не друкується"}} {
				i.application = append(i.application, record(filepath.Join(agent, item[0]), item[1]))
			}
		}
		if unit := i.value("fpm_service"); serviceName.MatchString(unit) {
			i.application = append(i.application, record(filepath.Join(unitsRoot, unit+".d", "observability-runtime-"+i.project+".conf"), "Runtime drop-in вихідної FPM-служби; переглянути перед переведенням на звичайні PHP ini"))
		}
		if path := i.value("magento_root"); path != "" {
			i.application = append(i.application, record(path, "Активний Magento release: зберегти; деінсталяція observability не видаляє код магазину"))
		}
	}
	for _, u := range strings.Fields(i.value("consumers")) {
		if serviceName.MatchString(u) {
			i.items = append(i.items, record(filepath.Join(unitsRoot, u+".d", "observability-"+i.project+".conf"), "Лише drop-in consumer, не його основний unit"))
		}
	}
}
func (i *inventory) composer() ([]string, []object) {
	direct := []string{}
	installed := []object{}
	dir := i.value("magento_root")
	if dir == "" {
		return direct, installed
	}
	packages := []string{"perspective/module-observability", "perspective/module-observability-otel", "perspective/module-observability-compat"}
	manifest, _ := read(filepath.Join(dir, "composer.json"), &i.warnings).(object)
	for _, name := range packages {
		for _, field := range []string{"require", "require-dev"} {
			deps, _ := manifest[field].(object)
			if _, ok := deps[name]; ok {
				direct = append(direct, name)
				break
			}
		}
	}
	data := read(filepath.Join(dir, "vendor/composer/installed.json"), &i.warnings)
	if m, ok := data.(object); ok {
		data = m["packages"]
	}
	rows, _ := data.([]any)
	for _, row := range rows {
		m, _ := row.(object)
		name, _ := m["name"].(string)
		if slices.Contains(packages, name) {
			version, ok := m["version"]
			if !ok {
				version = "?"
			}
			installed = append(installed, object{"name": name, "version": version})
		}
	}
	return direct, installed
}
func (i *inventory) variables() []string {
	vars := []string{"PROJECT=" + i.project}
	for _, pair := range [][2]string{{"AGENT", "agent_root"}, {"DEPLOY", "user"}, {"CONSUMERS", "consumers"}, {"GROUPS", "supervisor_groups"}} {
		if v := i.value(pair[1]); v != "" {
			vars = append(vars, pair[0]+"="+v)
		}
	}
	if len(i.units) > 0 {
		vars = append(vars, "UNITS="+strings.Join(i.units, " "))
	}
	for _, pair := range [][2]string{{"NGINX_VHOST", "nginx_vhost"}, {"NGINX_MAIN", "nginx_main"}} {
		if v := i.value(pair[1]); v != "" {
			vars = append(vars, pair[0]+"="+v)
		}
	}
	return vars
}

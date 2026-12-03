package manager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"victoria/internal/configfile"
	"victoria/internal/deployment"
)

const keys = "runtime architecture gateway_registry endpoint hostname environment magento_root agent_root node_name php_version features network namespace log_pvc nginx_status_url scrape_config binaries output tracing_provider trace_sample_rate"

func (m *manager) load(path string) error {
	source, err := configfile.Read(path)
	if err != nil {
		return err
	}
	fields := make(map[string]string)
	for k, v := range source {
		if !slices.Contains(strings.Fields(keys), k) {
			return fmt.Errorf("unknown project field %s", k)
		}
		if v == nil {
			continue
		}
		var value string
		if k == "features" {
			a, ok := v.([]any)
			if !ok {
				return errors.New("features має бути YAML-списком.")
			}
			var names []string
			for _, n := range a {
				s, ok := n.(string)
				if !ok {
					return errors.New("invalid feature name")
				}
				names = append(names, s)
			}
			value = strings.Join(names, ",")
		} else {
			value = fmt.Sprint(v)
		}
		if strings.ContainsAny(value, "\r\n\t\x00") {
			return errors.New("параметри мають бути однорядковими")
		}
		if value != "" {
			fields[k] = value
		}
	}
	m.fields = fields
	m.profile = path
	m.slug = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	m.allowHTTP = fields["endpoint"] != "" && read(filepath.Join(m.state, m.slug+".http")) == fields["endpoint"]
	return nil
}
func (m *manager) profilesDir() string { return filepath.Join(m.root, "config", "projects") }

// Prefer the canonical .yaml extension while supporting existing .yml profiles.
func (m *manager) profilePath(slug string) string {
	base := filepath.Join(m.profilesDir(), slug)
	if !exists(base+".yaml") && exists(base+".yml") {
		return base + ".yml"
	}
	return base + ".yaml"
}

func (m *manager) selectProject() error {
	dir := m.profilesDir()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var names []string
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		data, err := configfile.Read(filepath.Join(dir, entry.Name()))
		if err == nil && data["runtime"] != nil && data["endpoint"] != nil && data["hostname"] != nil {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		return errors.New("Проєктних YAML ще немає. Створіть середовище через головне меню.")
	}
	i := m.menu("Середовища (config/projects/)", 1, names...)
	if i == 0 {
		return nil
	}
	if err = m.load(filepath.Join(dir, names[i-1])); err != nil {
		return err
	}
	m.projectMenu()
	return nil
}
func (m *manager) field(key, label, def string) {
	if m.fields[key] != "" {
		def = m.fields[key]
	}
	m.fields[key] = m.ask(label, def)
}
func (m *manager) optional(key, label string) {
	m.field(key, label, "")
	if m.fields[key] == "" || m.fields[key] == "-" {
		delete(m.fields, key)
	}
}
func (m *manager) render(path, dest string, check bool) error {
	args := []string{m.slug, "--config", path}
	if dest != "" {
		args = append(args, "--output", dest)
	}
	if m.allowHTTP {
		args = append(args, "--allow-http")
	}
	if check {
		args = append(args, "--check")
	}
	return deployment.Project(args)
}
func (m *manager) edit(fresh bool) error {
	if fresh {
		m.slug = m.ask("Ідентифікатор середовища, наприклад houtenbouw-stage", "")
		if !slugRE.MatchString(m.slug) {
			return errors.New("потрібні 2–48 малих латинських літер, цифр і дефісів, перший символ літера")
		}
		m.profile = m.profilePath(m.slug)
		if exists(m.profile) {
			return errors.New("файл уже існує")
		}
		m.allowHTTP = false
		m.fields = map[string]string{"environment": "staging", "runtime": "native", "features": "otel,infrastructure"}
	} else if err := m.load(m.profile); err != nil {
		return err
	}
	if !m.location() {
		return nil
	}
	if err := m.endpoint(); err != nil {
		return err
	}
	if !m.features() {
		return nil
	}
	if ok, err := m.binaryChoice(); !ok || err != nil {
		return err
	}
	if m.yes("Налаштувати додаткові джерела метрик?", false) {
		m.optional("nginx_status_url", "Приватний Nginx stub_status URL; - щоб прибрати")
		m.optional("scrape_config", "YAML scrape jobs на центральному сервері; - щоб прибрати")
	}
	if m.done {
		return nil
	}
	settings := configfile.Object{}
	for key, value := range m.fields {
		settings[key] = value
	}
	settings["features"] = m.featureList()
	if v, ok := m.fields["trace_sample_rate"]; ok {
		n, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return err
		}
		settings["trace_sample_rate"] = n
	}
	data, err := yaml.Marshal(settings)
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.profile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	stage, err := os.CreateTemp(dir, ".manager-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(stage.Name())
	_, err = stage.Write(data)
	if err = errors.Join(err, stage.Close()); err != nil {
		return err
	}
	if err = m.render(stage.Name(), "", true); err != nil {
		return err
	}
	fmt.Printf("\nБуде збережено: %s\n%s", m.profile, data)
	choice := m.menu("Застосувати ці параметри?", 1, "Зберегти й підготувати комплект", "Тільки зберегти YAML")
	if choice == 0 {
		return nil
	}
	if original, err := os.ReadFile(m.profile); err == nil {
		if fresh {
			return errors.New("project appeared during editing")
		}
		if err = m.save(filepath.Join("backups", m.slug+"-"+time.Now().UTC().Format("20060102T150405.000000000")+".yaml"), strings.TrimSuffix(string(original), "\n")); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if fresh {
		if err = os.Link(stage.Name(), m.profile); err != nil {
			return err
		}
	} else if err = os.Rename(stage.Name(), m.profile); err != nil {
		return err
	}
	if m.allowHTTP {
		err = m.save(m.slug+".http", m.fields["endpoint"])
	} else {
		err = os.Remove(filepath.Join(m.state, m.slug+".http"))
		if os.IsNotExist(err) {
			err = nil
		}
	}
	if err != nil {
		return err
	}
	fmt.Println("Збережено", m.profile)
	if choice == 1 {
		return m.generate()
	}
	return nil
}
func (m *manager) location() bool {
	f := m.fields
	fmt.Printf("Налаштування %s. Порожня відповідь зберігає значення в дужках.\n", m.slug)
	options := []string{"Залишити: " + f["environment"], "staging", "production", "development", "Власна назва"}
	i := m.menu("Тип середовища", 1, options...)
	switch i {
	case 0:
		return false
	case 1:
		if f["environment"] == "" {
			f["environment"] = "staging"
		}
	case 5:
		m.field("environment", "Назва середовища", "")
	default:
		f["environment"] = options[i-1]
	}
	runtimes := []string{"native", "docker", "kubernetes", "warden", "hypernode"}
	i = m.menu("Як запущено магазин?", max(1, slices.Index(runtimes, f["runtime"])+1), "native: PHP та служби на Linux/systemd", "docker: звичайний Docker Compose", "kubernetes: Deployment/CronJob", "warden: локальне середовище розробки", "hypernode: керований хостинг, агенти через Supervisor від користувача app")
	if i == 0 {
		return false
	}
	f["runtime"] = runtimes[i-1]
	m.field("hostname", "Домен магазину без https://", "")
	magentoDefault, agentDefault := "/srv/shop/current", "/opt/observability/"+m.slug
	if f["runtime"] == "hypernode" {
		magentoDefault, agentDefault = "/data/web/magento2/current", "/data/web/observability-"+m.slug
	}
	m.field("magento_root", "Абсолютний каталог Magento на сервері магазину", magentoDefault)
	m.field("agent_root", "Каталог агентів на сервері магазину", agentDefault)
	m.field("node_name", "Унікальна назва вузла", m.slug+"-web-01")
	switch f["runtime"] {
	case "docker", "warden":
		m.field("network", "Наявна Docker-мережа PHP-контейнера магазину", "")
		delete(f, "namespace")
		delete(f, "log_pvc")
	case "kubernetes":
		m.field("namespace", "Namespace магазину", m.slug)
		m.optional("log_pvc", "PVC із журналами Magento; - щоб вимкнути файловий збір")
		delete(f, "network")
	default:
		delete(f, "network")
		delete(f, "namespace")
		delete(f, "log_pvc")
	}
	return !m.done
}

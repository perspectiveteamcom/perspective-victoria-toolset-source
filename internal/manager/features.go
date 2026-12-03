package manager

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

func (m *manager) endpoint() error {
	def := m.fields["endpoint"]
	if def == "" {
		def = read(filepath.Join(m.state, "endpoint"))
	}
	mode := m.menu("Як агенти звертатимуться до центру?", 1, "HTTPS: віддалений сервер або кластер, звичайне підключення", "HTTP: лише локальна перевірка або вже налаштований SSH-тунель")
	m.allowHTTP = false
	switch mode {
	case 0:
		return errors.New("скасовано")
	case 1:
		if !strings.HasPrefix(def, "https://") {
			def = ""
		}
		v := m.ask("HTTPS endpoint центру, наприклад https://telemetry.company.net", def)
		if !strings.HasPrefix(v, "https://") {
			return errors.New("потрібна адреса https://")
		}
		m.fields["endpoint"] = v
	case 2:
		switch m.fields["runtime"] {
		case "native":
			v := m.ask("Локальний endpoint (центр або SSH-тунель на сервері агентів)", "http://127.0.0.1:8427")
			if !regexp.MustCompile(`^http://(localhost|127\.0\.0\.1|\[::1\])(:[0-9]+)?/?$`).MatchString(v) {
				return errors.New("native HTTP дозволено лише через loopback. Docker-ім’я observability-ingress тут не працює")
			}
			m.fields["endpoint"] = v
		case "docker", "warden":
			v := m.ask("Приватний Docker endpoint у мережі vmauth та агентів", "http://observability-ingress:8427")
			if !regexp.MustCompile(`^http://[a-zA-Z0-9][a-zA-Z0-9-]*:[0-9]+/?$`).MatchString(v) {
				return errors.New("використайте внутрішній Docker-аліас із портом")
			}
			m.fields["endpoint"] = v
		default:
			return errors.New("для Kubernetes оберіть HTTPS endpoint")
		}
		m.allowHTTP = true
	}
	return nil
}
func (m *manager) featureList() []string {
	if m.fields["features"] == "" {
		return []string{}
	}
	return strings.Split(m.fields["features"], ",")
}
func (m *manager) has(k string) bool {
	f := m.featureList()
	if k == "otel" || k == "traces" {
		return slices.Contains(f, "traces") || slices.Contains(f, "otel")
	}
	return slices.Contains(f, k)
}
func (m *manager) features() bool {
	f := m.fields
	current := f["features"]
	if current == "" {
		current = "тільки файлові журнали й метрики агентів"
	}
	switch m.menu("Що збирати?", 1, "Залишити набір: "+current, "Сервер: траси Magento та метрики служб", "Сервер: траси, метрики служб і позначення релізів", "Обрати окремо: OpenTelemetry, Frontend RUM, PHP CPU, метрики, релізи", "Повний: OpenTelemetry, Frontend RUM, PHP CPU, метрики, релізи") {
	case 0:
		return false
	case 2:
		f["features"] = "otel,infrastructure"
	case 3:
		f["features"] = "otel,infrastructure,releases"
	case 5:
		f["features"] = "otel,rum,profiles,infrastructure,releases"
	case 4:
		var selected []string
		for _, pair := range [][2]string{{"otel", "Серверні траси Magento через OpenTelemetry"}, {"rum", "Frontend RUM: Web Vitals та JS-помилки (Perspective_Observability)"}, {"profiles", "PHP CPU-профілі: Excimer (Perspective_Observability)"}, {"infrastructure", "Метрики служб: БД, Redis, FPM та інші експортери"}, {"releases", "Позначення релізів із CI"}} {
			if m.yes(pair[1], m.has(pair[0])) {
				selected = append(selected, pair[0])
			}
		}
		f["features"] = strings.Join(selected, ",")
	}
	if m.has("profiles") && !m.has("otel") {
		f["features"] += ",otel"
		fmt.Println("Додано серверні траси для комплекту з CPU-профілями.")
	}
	if m.has("otel") {
		versions := []string{"8.3", "8.4", "8.5", "8.2", "8.1", "8.0", "7.4"}
		fmt.Println("Вкажіть PHP саме магазину. PHP 8.1–8.5 використовують нативний адаптер OpenTelemetry; PHP 7.4/8.0 — Compat через Zipkin та ext-curl.")
		fmt.Println("Базові тести інтеграції виконано на Magento 2.4.8-p3 з PHP 8.3 та 8.4. PHP 8.5 ще не перевірено.")
		i := m.menu("Версія PHP на проєкті", max(1, slices.Index(versions, f["php_version"])+1), versions...)
		if i == 0 {
			return false
		}
		f["php_version"] = versions[i-1]
		f["tracing_provider"] = "otel"
		m.field("trace_sample_rate", "Частка traces для зберігання: від 0 до 1", "0.1")
	} else {
		delete(f, "php_version")
		f["tracing_provider"] = "none"
	}
	return !m.done
}
func (m *manager) binaryChoice() (bool, error) {
	f := m.fields
	if f["runtime"] != "native" && f["runtime"] != "hypernode" {
		delete(f, "binaries")
		return true, nil
	}
	choice := m.menu("Програми для агентів (native/hypernode)", 1, "Підготувати тут через Docker; на сервері магазину Docker не потрібен", "Взяти вже підготовлений каталог із manifest.json та SHA256SUMS", "Уже встановлені в /usr/local/bin на сервері магазину (лише native)")
	if choice == 3 && f["runtime"] == "hypernode" {
		return false, errors.New("hypernode не має root-доступу; використайте підготовлений каталог бінарників")
	}
	if choice == 0 {
		return false, nil
	}
	if choice == 1 || choice == 3 {
		defaultChoice := 1
		if f["architecture"] == "arm64" || (f["architecture"] == "" && runtime.GOARCH == "arm64") {
			defaultChoice = 2
		}
		i := m.menu("Архітектура сервера магазину (uname -m)", defaultChoice, "amd64: x86_64", "arm64: aarch64")
		if i == 0 {
			return false, nil
		}
		arch := "amd64"
		if i == 2 {
			arch = "arm64"
		}
		f["architecture"] = arch
	}
	switch choice {
	case 1:
		components := "core"
		if m.has("infrastructure") {
			components = "exporters"
		}
		data, err := os.ReadFile(filepath.Join(m.root, "config/service-templates.yaml"))
		if err != nil {
			return false, err
		}
		sum := sha256.Sum256(data)
		name := fmt.Sprintf("linux-%s-%s-%x", f["architecture"], components, sum[:6])
		path, err := filepath.Rel(m.profilesDir(), filepath.Join(m.root, ".local", "build", name))
		if err != nil {
			return false, err
		}
		f["binaries"] = path
	case 2:
		delete(f, "architecture") // Read the target from the selected binary manifest.
		m.field("binaries", "Каталог бінарників на центральному сервері", "")
	case 3:
		delete(f, "binaries")
		fmt.Println("На сервері мають існувати otelcol-contrib та vmagent-prod; для infrastructure також експортери.")
	}
	return !m.done, nil
}

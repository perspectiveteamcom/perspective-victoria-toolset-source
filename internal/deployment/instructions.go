package deployment

import (
	"fmt"
	"path"
	"strings"

	"victoria/docs"
)

func (b bundle) finish() error {
	var namespace, module, php, inventory any
	if b.Runtime == "kubernetes" {
		namespace = b.Namespace
	}
	if b.Module() != "" {
		module = b.Module()
	}
	if b.PHPVersion != "" {
		php = b.PHPVersion
	}
	if b.Runtime == "native" || b.Runtime == "hypernode" {
		inventory = object{"schema": 1, "transport": "vmagent_self_scrape"}
	}
	buffers := []string{"collector", "vmagent"}
	if b.Has("profiles") {
		buffers = append(buffers, "profiles")
	}
	features := b.Features
	if features == nil {
		features = []string{}
	}
	metadata := object{"bundle_format": "agent-only-v1", "runtime": b.Runtime, "project": b.Slug, "environment": b.Environment, "node": b.NodeName, "agent_root": b.AgentRoot, "magento_root": b.MagentoRoot, "hostname": b.Hostname, "central_endpoint": b.Endpoint, "namespace": namespace, "features": features, "php_version": php, "metric_source_inventory": inventory, "server_module": module, "tracing_provider": b.Provider, "trace_sample_rate": b.SampleRate, "magento_package": nil, "local_buffers": buffers, "central_read_credentials_included": false}
	if b.Runtime == "native" || b.Runtime == "hypernode" {
		metadata["architecture"] = b.Architecture
	}
	if err := b.json("agent/deployment.json", metadata); err != nil {
		return err
	}
	guide := "Пакет проєкту: " + b.Slug + "; середовище: " + b.Environment + "; виконання: " + b.Runtime + "\nНа сервер проєкту передавайте лише agent/. central/ містить права читання й залишається в центрі.\nНалаштуйте залежності Magento за https://github.com/perspectiveteamcom/perspective-victoria-toolset-source/blob/main/docs/confluence/devops/project-installation/magento-installation.md.\nЗбережіть composer.json і composer.lock у репозиторії магазину та використовуйте composer install у deployment.\n"
	if module != nil {
		guide += "Для серверного трасування встановіть також " + b.Module() + " через Composer.\n"
	}
	guide += "Агенти: див. agent/README.md; команди Composer також показує проєктний майстер.\nНа кожному вузлі задайте унікальну ідентичність; не запускайте двох читачів тих самих журналів.\n"
	if err := b.file("README.txt", guide, 0600); err != nil {
		return err
	}
	steps := map[string]string{"native": "sudo ./observability-agent setup — підготовка сервера, ручний Composer, потім завершення через той самий майстер", "hypernode": "./observability-agent hypernode preflight --bundle . ; потім ./observability-agent hypernode install --bundle . — під користувачем app, без root", "docker": "docker compose up -d", "warden": "docker compose up -d (агенти); warden.fragment.yml об’єднати з конфігурацією застосунку", "kubernetes": "створити Secret observability-write; kubectl apply -f kubernetes.json; адаптувати application.patch.json"}
	list := strings.Join(features, ", ")
	if list == "" {
		list = "немає"
	}
	text := "# Агенти " + b.Slug + "\n\nОбрано: " + b.Runtime + ". Додаткові функції: " + list + ".\n\n" + steps[b.Runtime] + ".\n\n"
	if b.Runtime == "kubernetes" {
		for _, g := range []struct{ feature, name string }{{"rum", "rum-gateway"}, {"profiles", "profile-gateway"}} {
			if b.Has(g.feature) {
				image, err := b.gatewayImage(g.name)
				if err != nil {
					return err
				}
				text += "Перед kubectl apply з каталогу agent опублікуйте образ у registry, доступному кластеру: `docker buildx build --platform linux/amd64,linux/arm64 --push -t " + image + " ./" + g.name + "`. Префікс registry задається через --gateway-registry під час render-project.\n\n"
			}
		}
	}
	if b.Runtime == "native" {
		text += "Майстер запитає користувача, шляхи, PHP/FPM та адреси служб і підготує конфігурації. "
	} else {
		text += "Перед запуском перевірте адреси служб, права читання журналів Magento та php.env для PHP-процесів. "
	}
	text += "На сервері не потрібні центральні скрипти, тести або Node.js.\n"
	if b.Runtime == "native" {
		text += "\nДля метрик Magento cron підготуйте [доступ до cron_schedule](mysql-monitoring.md#метрики-magento-cron) на одному вузлі для кожної БД. На чинному сервері запустіть `sudo ./observability-agent setup --cron-metrics` (пункт 8).\n"
		text += "\nДо вибору MySQL створіть [користувача БД](mysql-monitoring.md). Для очищення перед повторною інсталяцією: `sudo ./observability-agent uninstall-plan` формує лише звіт; усі зміни описані як [ручна деінсталяція](project-uninstallation.md).\n"
	}
	if b.Runtime == "hypernode" {
		text += "\nHypernode: процеси запускаються через Supervisor від користувача app; root і systemd не потрібні. Стан і черги зберігаються поза document root і не залежать від релізів Magento. Обслуговування: `hypernode status`, `hypernode upgrade --bundle DIR`, `hypernode rollback`. Nginx snippet для RUM: agent/nginx-rum.conf.\n"
	}
	if b.Tracing() {
		if b.Module() == "ObservabilityCompat" {
			text += "\n**Адаптер Compat (PHP 7.4-8.0) — траси через Magento-плагіни та Zipkin.** Пряма інструментація PDO/cURL поза адаптерами Magento не виконується; потрібен `ext-curl`. Нативне розширення OpenTelemetry не потрібне й не має бути увімкненим. "
		} else {
			text += "\n**OpenTelemetry ще не готовий до production.** Покриття запитів і cron, повні HTTP alerts та безпечне перемикання залишаються неперевіреними. Не підключайте `php.env`, PHP extensions або application patches до production до завершення перевірок. PHP distro вже містить PDO instrumentation; не встановлюйте другий Composer PDO пакет для цього runtime. "
			if b.Runtime == "native" {
				text += "Майстер блокує підготовку та завершення deployment. "
			}
		}
		text += "[Налаштування PHP для перевірки](php-environment.md).\n"
	}
	if b.Has("releases") {
		endpoint := "http://127.0.0.1:4318"
		if b.Runtime == "hypernode" {
			endpoint = fmt.Sprintf("http://127.0.0.1:%d", b.Settings.hypernodePorts().Collector)
		}
		text += "\nCI (Linux amd64; для ARM64 замініть amd64 на arm64): `./release-marker/linux-amd64/release-marker --endpoint " + endpoint + " --version TAG --status succeeded`.\n"
	}
	return b.file("agent/README.md", text, 0600)
}

func (b bundle) agentDocs() error {
	for _, source := range []string{
		"confluence/devops/project-installation/project-uninstallation.md",
		"confluence/devops/project-instance/mysql-monitoring.md",
	} {
		text, err := docs.Agent.ReadFile(source)
		if err != nil {
			return err
		}
		if err = b.file("agent/"+path.Base(source), string(text), 0644); err != nil {
			return err
		}
	}
	return nil
}

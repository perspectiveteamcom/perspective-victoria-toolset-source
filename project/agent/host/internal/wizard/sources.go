package wizard

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

func (w *Wizard) services() error {
	c := w.Config
	ports := [][2]string{{"collector_port", "4318"}, {"metrics_port", "8888"}, {"vmagent_port", "8429"}, {"health_port", "13133"}, {"rum_port", "8081"}, {"profiles_port", "8082"}, {"zipkin_port", "9411"}}
	for _, p := range ports {
		if c[p[0]] == "" {
			c[p[0]] = p[1]
		}
	}
	if w.yes("Змінити локальні порти агентів (наприклад, для другого магазину на хості)?", false) {
		for _, p := range ports {
			w.field(p[0], p[0], p[1])
		}
	}
	c["nginx"] = "no"
	if w.feature("rum") {
		w.choice("nginx", "Підключити RUM location у Nginx цього магазину?", true)
	}
	prompted := c["nginx"] == "yes" || c["fpm_mode"] == "isolated"
	if prompted {
		w.nginxPaths()
		w.field("nginx_vhost", "Файл vhost із server_name цього магазину", "/etc/nginx/sites-available/"+c["hostname"])
	}
	if !w.feature("infrastructure") {
		return w.err
	}
	w.field("metric_services", "Метрики служб: node redis mysql fpm opensearch rabbitmq varnish nginx; - пропустити", "node")
	for _, name := range strings.Fields("node redis mysql fpm opensearch rabbitmq varnish nginx") {
		c["metric_"+name] = "no"
		if slices.Contains(strings.Fields(c["metric_services"]), name) {
			c["metric_"+name] = "yes"
		}
	}
	if c["metric_node"] == "yes" {
		w.field("node_mode", "Node exporter: managed або existing", "managed")
		switch c["node_mode"] {
		case "managed":
		case "existing":
			w.field("node_address", "Наявний node exporter: loopback host:port", "127.0.0.1:9100")
		default:
			return errors.New("оберіть managed або existing для node exporter")
		}
	}
	if c["metric_redis"] == "yes" {
		w.field("address_redis", "Redis URI", "redis://127.0.0.1:6379")
	}
	if c["metric_mysql"] == "yes" {
		w.say("MySQL exporter використовує TCP. Створіть або оберіть користувача моніторингу з правами, описаними в mysql-monitoring.md.")
		w.field("address_mysql", "MySQL TCP address (host:port)", "127.0.0.1:3306")
		w.field("mysql_user", "Наявний користувач MySQL для моніторингу", "observability")
		c["mysql_password"] = w.ask("Пароль користувача MySQL (Enter зберігає попередній)", c["mysql_password"], true)
		if c["mysql_password"] == "" {
			return errors.New("для MySQL exporter через TCP потрібен пароль")
		}
	}
	if c["metric_fpm"] == "yes" {
		w.field("fpm_status_address", "Окремий loopback status listener FPM", "127.0.0.1:9001")
	}
	if c["metric_opensearch"] == "yes" {
		w.field("address_opensearch", "OpenSearch/Elasticsearch URL", "http://127.0.0.1:9200")
	}
	if c["metric_rabbitmq"] == "yes" {
		w.field("rabbitmq_mode", "RabbitMQ metrics: existing або managed", "existing")
		switch c["rabbitmq_mode"] {
		case "managed":
			w.field("rabbitmq_ctl", "rabbitmqctl із каталогу CLI цього брокера", lookup("rabbitmqctl", "/usr/sbin/rabbitmqctl"))
			w.field("rabbitmq_service", "Локальна systemd-служба RabbitMQ", "rabbitmq-server.service")
			w.field("rabbitmq_config", "Чинний rabbitmq.conf; auto якщо він один", "auto")
			w.field("rabbitmq_port", "Приватний порт RabbitMQ metrics", "15692")
			c["address_rabbitmq"] = "127.0.0.1:" + c["rabbitmq_port"]
		case "existing":
			w.field("address_rabbitmq", "RabbitMQ Prometheus endpoint host:port", "127.0.0.1:15692")
		default:
			return errors.New("оберіть existing або managed для RabbitMQ")
		}
		w.field("rabbitmq_metrics_path", "Шлях RabbitMQ metrics (/metrics, /metrics/per-object або /metrics/detailed)", "/metrics/detailed")
	}
	if c["metric_varnish"] == "yes" {
		w.field("address_varnish", "Varnish TCP address", "127.0.0.1:6081")
	}
	if c["metric_nginx"] == "yes" {
		mode := "managed"
		if c["nginx_status_url"] != "" {
			mode = "existing"
		}
		w.field("nginx_status_mode", "Nginx status: managed або existing", mode)
		switch c["nginx_status_mode"] {
		case "managed":
			if !prompted {
				w.nginxPaths()
			}
			w.field("nginx_status_port", "Приватний порт Nginx status", "18080")
			w.field("nginx_status_file", "Окремий файл status поза conf.d/sites-enabled wildcard includes", filepath.Join(filepath.Dir(c["nginx_main"]), "observability", c["project"]+"-status.conf"))
		case "existing":
			w.field("nginx_status_url", "URL приватного Nginx stub_status", "http://127.0.0.1:8080/stub_status")
		default:
			return errors.New("оберіть managed або existing для Nginx status")
		}
	}
	return w.err
}
func (w *Wizard) nginxPaths() {
	w.field("nginx_bin", "Бінарник Nginx", lookup("nginx", "/usr/sbin/nginx"))
	w.field("nginx_main", "Головний nginx.conf із блоком http", "/etc/nginx/nginx.conf")
}

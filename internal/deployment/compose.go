package deployment

import (
	"fmt"
	"strings"
)

func (b bundle) compose(env map[string]string) error {
	services := object{}
	for _, name := range []string{"collector", "vmagent", "redis-exporter", "mysql-exporter", "fpm-exporter", "opensearch-exporter", "blackbox", "node-exporter", "rum-gateway", "profile-gateway", "deployment-marker"} {
		svc, err := b.service(name)
		if err != nil {
			return err
		}
		delete(svc, "ports")
		svc["networks"] = []string{"default", "project"}
		switch name {
		case "collector":
			svc["networks"] = object{"default": object{}, "project": object{"aliases": []string{"observability-collector"}}}
			svc["volumes"] = []string{"./collector.yaml:/etc/otel/config.yaml:ro", "${MAGENTO_ROOT:?Set MAGENTO_ROOT}/var/log:/var/log/magento:ro", "collector-queue:/var/lib/otelcol"}
			svc["environment"] = object{"INGEST_TOKEN": "${INGEST_TOKEN:?Missing ingest token}", "OBSERVABILITY_NODE": "${OBSERVABILITY_NODE:?Set a unique node identity}"}
		case "vmagent":
			svc["volumes"] = []string{"./scrape.yml:/etc/vmagent/scrape.yml:ro", "./write-token:/run/secrets/write-token:ro", "metrics-queue:/queue"}
			if err = set(svc, "-remoteWrite.url="+strings.TrimRight(b.Endpoint, "/")+"/prometheus/api/v1/write", "command", 1); err != nil {
				return err
			}
			svc["command"] = append(svc["command"].([]any), "-remoteWrite.bearerTokenFile=/run/secrets/write-token")
		case "rum-gateway":
			if !b.Has("rum") {
				continue
			}
			svc["build"] = object{"context": "./rum-gateway"}
			svc["environment"] = object{"RUM_ALLOWED_ORIGINS": "https://" + b.Hostname, "RUM_SERVICE_NAME": b.Slug + "-browser", "COLLECTOR_ENDPOINT": "http://observability-collector:4318"}
		case "profile-gateway":
			if !b.Has("profiles") {
				continue
			}
			svc["build"] = object{"context": "./profile-gateway"}
			svc["volumes"] = []string{"profile-queue:/data"}
			svc["environment"] = object{"PROFILE_BACKEND": strings.TrimRight(b.Endpoint, "/") + "/profiles", "INGEST_TOKEN": "${INGEST_TOKEN:?Missing ingest token}", "PROFILE_SERVICE_NAME": b.Slug + "-magento", "PROFILE_PROJECT": b.Slug, "PROFILE_ENVIRONMENT": b.Environment}
		case "deployment-marker":
			if !b.Has("releases") {
				continue
			}
			svc["networks"] = []string{"default"}
			svc["build"] = object{"context": "./release-marker"}
		default:
			if !b.Has("infrastructure") {
				continue
			}
			svc["profiles"] = []string{"infrastructure"}
			switch name {
			case "mysql-exporter":
				svc["profiles"] = []string{"mysql"}
				svc["volumes"] = []string{"./mysql-exporter.cnf:/etc/exporter.cnf:ro"}
				err = set(svc, "--mysqld.address=${MYSQL_ADDRESS:-db:3306}", "command", 1)
			case "blackbox":
				svc["volumes"] = []string{"./blackbox.yml:/etc/blackbox/config.yml:ro"}
			case "node-exporter":
				svc["networks"] = []string{"default"}
			case "redis-exporter":
				err = set(svc, "${REDIS_ADDR:-redis://redis:6379}", "environment", "REDIS_ADDR")
			case "fpm-exporter":
				err = set(svc, "${PHP_FPM_SCRAPE_URI:-tcp://php-fpm:9000/fpm-status}", "environment", "PHP_FPM_SCRAPE_URI")
			case "opensearch-exporter":
				err = set(svc, "--es.uri=${OPENSEARCH_URI:-http://opensearch:9200}", "command", 0)
			}
			if err != nil {
				return err
			}
		}
		services[name] = svc
	}
	volumes := object{"collector-queue": object{}, "metrics-queue": object{}}
	if b.Has("profiles") {
		volumes["profile-queue"] = object{}
	}
	config := object{"name": boundedName("observability-"+b.Slug+"-"+b.NodeName, 40), "services": services, "volumes": volumes, "networks": object{"default": object{}, "project": object{"external": true, "name": "${PROJECT_NETWORK:?Set PROJECT_NETWORK}"}}}
	if err := b.json("agent/compose.yaml", config); err != nil {
		return err
	}
	if err := b.file("agent/.env", fmt.Sprintf("INGEST_TOKEN=%s\nMAGENTO_ROOT=%s\nPROJECT_NETWORK=%s\nOBSERVABILITY_NODE=%s\n", b.value("ingest_token"), b.MagentoRoot, b.Network, b.NodeName), 0600); err != nil {
		return err
	}
	if b.Runtime == "warden" {
		return b.json("agent/warden.fragment.yml", object{"services": object{"php-fpm": object{"environment": env, "volumes": []string{b.AgentRoot + "/php-fpm.conf:/etc/php-fpm.d/zz-observability.conf:ro"}}, "php-debug": object{"environment": object{"OTEL_SDK_DISABLED": "true", "OTEL_PHP_AUTOLOAD_ENABLED": "false", "OTEL_PHP_DISABLED_INSTRUMENTATIONS": "magento2,pdo,curl"}}}})
	}
	return b.json("agent/docker.fragment.yml", object{"services": object{"php-fpm": object{"env_file": []string{b.AgentRoot + "/php.env"}, "volumes": []string{b.AgentRoot + "/php-fpm.conf:${PHP_FPM_CONFIG_DIR:?Set the PHP pool configuration directory}/zz-observability.conf:ro"}}}})
}

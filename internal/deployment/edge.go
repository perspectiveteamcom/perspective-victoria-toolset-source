package deployment

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"victoria/internal/configfile"
)

func (b bundle) write() error {
	if err := os.MkdirAll(filepath.Join(b.stage, "agent"), 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(b.stage, "central"), 0700); err != nil {
		return err
	}
	if err := b.file("agent/write-token", b.value("ingest_token"), 0600); err != nil {
		return err
	}
	for _, item := range []struct {
		v    any
		path []any
	}{
		{strings.TrimRight(b.Endpoint, "/"), []any{"exporters", "otlp_http/backend", "endpoint"}},
		{true, []any{"extensions", "file_storage", "create_directory"}},
		{b.Slug, []any{"processors", "resource/project", "attributes", 0, "value"}},
		{b.Environment, []any{"processors", "resource/project", "attributes", 1, "value"}},
		{b.Slug + "-magento", []any{"processors", "resource/project", "attributes", 2, "value"}},
		{b.Slug + "-nginx", []any{"processors", "resource/nginx", "attributes", 0, "value"}},
	} {
		if err := set(b.collector, item.v, item.path...); err != nil {
			return err
		}
	}
	if err := b.json("agent/collector.yaml", b.collector); err != nil {
		return err
	}
	if err := b.centralFiles(); err != nil {
		return err
	}
	if err := b.edgeCollector(); err != nil {
		return err
	}
	if err := b.scrape(); err != nil {
		return err
	}
	if b.Has("infrastructure") {
		box, err := configfile.Read(filepath.Join(b.root, "config/blackbox.yml"))
		if err != nil {
			return err
		}
		if err = set(box, b.Hostname, "modules", "http_local", "http", "headers", "Host"); err != nil {
			return err
		}
		if err = b.json("agent/blackbox.yml", box); err != nil {
			return err
		}
	}
	env, err := b.phpEnvironment()
	if err != nil {
		return err
	}
	if err = b.featureFiles(); err != nil {
		return err
	}
	switch b.Runtime {
	case "native":
		err = b.native()
	case "hypernode":
		err = b.hypernode()
	case "kubernetes":
		err = b.kubernetes(env)
	default:
		err = b.compose(env)
	}
	if err != nil {
		return err
	}
	return b.finish()
}
func (b bundle) state() string {
	if b.Runtime == "native" {
		return "/var/lib/observability-" + b.Slug
	}
	if b.Runtime == "hypernode" {
		return b.Settings.hypernodeStatePath()
	}
	return "/data"
}
func (b bundle) local() bool {
	return b.Runtime == "native" || b.Runtime == "kubernetes" || b.Runtime == "hypernode"
}
func child(o object, k string) object { v, _ := o[k].(object); return v }

func (b bundle) edgeCollector() error {
	c := b.collector
	receiver, ext, service := child(c, "receivers"), child(c, "extensions"), child(c, "service")
	pipelines := child(service, "pipelines")
	resource := child(child(c, "processors"), "resource/project")
	attrs, ok := resource["attributes"].([]any)
	if !ok || receiver == nil || pipelines == nil {
		return errors.New("invalid collector template")
	}
	resource["attributes"] = append(attrs, object{"key": "service.instance.id", "value": "${env:OBSERVABILITY_NODE}", "action": "insert"})
	if b.NginxStatusURL == "" {
		delete(receiver, "nginx")
		delete(pipelines, "metrics/nginx")
	} else if err := set(receiver, b.NginxStatusURL, "nginx", "endpoint"); err != nil {
		return err
	}
	if b.Runtime == "kubernetes" && b.LogPVC == "" {
		delete(receiver, "filelog/magento")
		logs := child(pipelines, "logs")
		inputs, ok := logs["receivers"].([]any)
		if !ok {
			return errors.New("invalid logs receivers")
		}
		logs["receivers"] = slices.DeleteFunc(inputs, func(x any) bool { return x == "filelog/magento" })
	}
	host := "0.0.0.0"
	if b.Runtime == "native" || b.Runtime == "hypernode" {
		host = "127.0.0.1"
	}
	if b.Module() == "ObservabilityCompat" {
		receiver["zipkin"] = object{"endpoint": host + ":9411"}
		traces := child(pipelines, "traces")
		inputs, ok := traces["receivers"].([]any)
		if !ok {
			return errors.New("invalid traces receivers")
		}
		traces["receivers"] = append(inputs, "zipkin")
	}
	if b.local() {
		if err := set(receiver, host+":4318", "otlp", "protocols", "http", "endpoint"); err != nil {
			return err
		}
		if err := set(ext, host+":13133", "health_check", "endpoint"); err != nil {
			return err
		}
		if err := set(ext, b.state()+"/collector", "file_storage", "directory"); err != nil {
			return err
		}
		if err := set(service, "127.0.0.1", "telemetry", "metrics", "readers", 0, "pull", "exporter", "prometheus", "host"); err != nil {
			return err
		}
	}
	if b.Runtime == "hypernode" {
		if err := b.hypernodeLocalBind(c, b.Settings.hypernodePorts()); err != nil {
			return err
		}
		var paths []string
		for _, name := range []string{"system.log", "exception.log", "cron.log"} {
			paths = append(paths, b.MagentoRoot+"/var/log/"+name)
		}
		if err := set(receiver, paths, "filelog/magento", "include"); err != nil {
			return err
		}
		return b.json("agent/collector.yaml", c)
	}
	if b.Runtime == "native" {
		var paths []string
		for _, name := range []string{"system.log", "exception.log", "cron.log"} {
			paths = append(paths, b.MagentoRoot+"/var/log/"+name)
		}
		if err := set(receiver, paths, "filelog/magento", "include"); err != nil {
			return err
		}
	}
	return b.json("agent/collector.yaml", c)
}
func (b bundle) scrape() error {
	var jobs []object
	seen := map[string]bool{}
	for _, item := range [][3]string{{"collector", "collector:8888", "127.0.0.1:8888"}, {"vmagent", "vmagent:8429", "127.0.0.1:8429"}, {"profile-gateway", "profile-gateway:8080", "127.0.0.1:8082"}} {
		if item[0] == "profile-gateway" && !b.Has("profiles") {
			continue
		}
		addr := item[1]
		if b.local() {
			addr = item[2]
		}
		if b.Runtime == "hypernode" {
			ports := b.Settings.hypernodePorts()
			switch item[0] {
			case "collector":
				addr = fmt.Sprintf("127.0.0.1:%d", ports.CollectorMetrics)
			case "vmagent":
				addr = fmt.Sprintf("127.0.0.1:%d", ports.VMAgent)
			case "profile-gateway":
				addr = fmt.Sprintf("127.0.0.1:%d", ports.Profile)
			}
		}
		seen[item[0]] = true
		jobs = append(jobs, object{"job_name": item[0], "static_configs": []object{{"targets": []string{addr}}}})
	}
	if b.ScrapeConfig != "" {
		data, err := os.ReadFile(b.ScrapeConfig)
		if err != nil {
			return err
		}
		var extra []object
		if err = yaml.Unmarshal(data, &extra); err != nil {
			return err
		}
		if extra == nil {
			return errors.New("expected a list of scrape jobs")
		}
		for _, job := range extra {
			name, ok := job["job_name"].(string)
			if !ok || seen[name] {
				return fmt.Errorf("missing or duplicate scrape job name %q", name)
			}
			switch name {
			case "mysql", "mariadb", "redis", "valkey", "php-fpm", "phpfpm", "fpm", "opensearch", "elasticsearch", "varnish":
				if job["scrape_interval"] == nil && job["scrape_timeout"] == nil {
					job["scrape_interval"] = "10s"
				}
			}
			seen[name] = true
			jobs = append(jobs, job)
		}
	}
	return b.json("agent/scrape.yml", object{"global": object{"scrape_interval": "15s", "external_labels": object{"project": b.Slug, "environment": b.Environment, "agent_node": b.NodeName}}, "scrape_configs": jobs})
}

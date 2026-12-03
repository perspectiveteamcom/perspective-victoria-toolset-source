package deployment

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"victoria/internal/configfile"
)

func envText(env map[string]string, format string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&out, format, k, env[k])
	}
	return out.String()
}
func (b bundle) gatewayEnv() map[string]string {
	collector := "http://observability-collector:4318"
	if b.local() {
		collector = "http://127.0.0.1:4318"
	}
	if b.Runtime == "hypernode" {
		collector = fmt.Sprintf("http://127.0.0.1:%d", b.Settings.hypernodePorts().Collector)
	}
	return map[string]string{"INGEST_TOKEN": b.value("ingest_token"), "OBSERVABILITY_NODE": b.NodeName, "PROFILE_BACKEND": strings.TrimRight(b.Endpoint, "/") + "/profiles", "PROFILE_SERVICE_NAME": b.Slug + "-magento", "PROFILE_PROJECT": b.Slug, "PROFILE_ENVIRONMENT": b.Environment, "RUM_ALLOWED_ORIGINS": "https://" + b.Hostname, "RUM_SERVICE_NAME": b.Slug + "-browser", "COLLECTOR_ENDPOINT": collector}
}
func (b bundle) phpEnvironment() (map[string]string, error) {
	defaults, err := configfile.Read(filepath.Join(b.root, "project/php/environment.json"))
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for k, v := range defaults {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("expected string for %s", k)
		}
		env[k] = s
	}
	collector, profile := "observability-collector", "profile-gateway:8080"
	switch b.Runtime {
	case "native":
		collector = "127.0.0.1"
		profile = "127.0.0.1:8082"
	case "hypernode":
		ports := b.Settings.hypernodePorts()
		collector = fmt.Sprintf("127.0.0.1:%d", ports.Collector)
		profile = fmt.Sprintf("127.0.0.1:%d", ports.Profile)
	case "kubernetes":
		collector = "observability." + b.Namespace + ".svc.cluster.local"
		profile = collector + ":8082"
	}
	env["OTEL_SERVICE_NAME"] = b.Slug + "-magento"
	env["OTEL_EXPORTER_OTLP_ENDPOINT"] = "http://" + collector + ":4318"
	env["OTEL_RESOURCE_ATTRIBUTES"] = "service.namespace=" + b.Slug + ",deployment.environment.name=" + b.Environment + ",project=" + b.Slug + ",service.instance.id=" + b.NodeName
	env["OTEL_TRACES_SAMPLER_ARG"] = b.Rate()
	env["OBSERVABILITY_PROFILING_ENDPOINT"] = "http://" + profile + "/v1/profiles"
	env["OBSERVABILITY_PROFILING_ENABLED"] = fmt.Sprint(b.Has("profiles"))
	automatic := b.Module() == "ObservabilityOtel"
	if b.Module() == "ObservabilityCompat" {
		delete(env, "OTEL_PHP_DISABLED_INSTRUMENTATIONS")
		env["OBSERVABILITY_COMPAT_ENABLED"] = "true"
		env["OTEL_EXPORTER_ZIPKIN_ENDPOINT"] = "http://" + collector + ":9411/api/v2/spans"
		env["OTEL_EXPORTER_OTLP_PROTOCOL"] = "http/json"
	}
	env["OTEL_PHP_AUTOLOAD_ENABLED"] = fmt.Sprint(automatic)
	env["OTEL_SDK_DISABLED"] = fmt.Sprint(b.Provider != "otel")
	if err = b.file("agent/php.env", envText(env, "%s=%s\n"), 0600); err != nil {
		return nil, err
	}
	fpm := "[www]\n; Merge into the actual application pool, not every pool on this host.\n" + envText(env, "env[%[1]s] = $%[1]s\n")
	if err = b.file("agent/php-fpm.conf", fpm, 0600); err != nil {
		return nil, err
	}
	ini := ""
	if automatic {
		ini = "extension=opentelemetry.so\nextension=protobuf.so\n"
	}
	if b.Has("profiles") {
		ini += "extension=excimer.so\n"
	}
	if err = b.file("agent/php-extensions.ini", ini, 0600); err != nil {
		return nil, err
	}
	if automatic {
		names := []string{"otel-fork.json"}
		if b.Runtime == "native" || b.Runtime == "hypernode" {
			names = append(names, "otel-distro.json", "environment-otel-distro.json", "otel-extension.json")
		}
		for _, name := range names {
			if err = b.copy("project/php/"+name, "agent/"+name, 0600); err != nil {
				return nil, err
			}
		}
	}
	if b.Tracing() {
		if err = b.copy("project/agent/php-environment.md", "agent/php-environment.md", 0600); err != nil {
			return nil, err
		}
	}
	return env, b.phpImage(automatic)
}

func (b bundle) phpImage(automatic bool) error {
	if !automatic && !b.Has("profiles") {
		return nil
	}
	versions, err := configfile.Read(filepath.Join(b.root, "project/php/versions.json"))
	if err != nil {
		return err
	}
	for key := range versions {
		if automatic && (key == "opentelemetry" || key == "protobuf") {
			continue
		}
		if b.Has("profiles") && strings.HasPrefix(key, "excimer") {
			continue
		}
		delete(versions, key)
	}
	if err = b.json("agent/php-versions.json", versions); err != nil {
		return err
	}
	if b.Runtime == "native" || b.Runtime == "hypernode" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(b.root, "project/php/Dockerfile.template"))
	if err != nil {
		return err
	}
	text := string(data)
	for kind, keep := range map[string]bool{"OTEL": automatic, "PROFILES": b.Has("profiles")} {
		if !keep {
			text = regexp.MustCompile("(?s)# BEGIN OPTIONAL "+kind+".*?# END OPTIONAL "+kind+"\n").ReplaceAllString(text, "")
		}
	}
	for k, v := range versions {
		text = strings.ReplaceAll(text, "@"+strings.ToUpper(k)+"@", fmt.Sprint(v))
	}
	return b.file("agent/Dockerfile.php", text, 0600)
}
func (b bundle) featureFiles() error {
	if err := b.gateways(); err != nil {
		return err
	}
	if b.Has("releases") {
		if err := b.binaryContext("release-marker"); err != nil {
			return err
		}
	}
	if !b.Has("rum") {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(b.root, "project/nginx/rum.conf"))
	if err != nil {
		return err
	}
	original := "    set $observability_rum_backend rum-gateway:8080;\n    proxy_pass http://$observability_rum_backend/v1/browser;"
	to := "    resolver 127.0.0.11 valid=30s ipv6=off;\n" + original
	switch b.Runtime {
	case "native":
		to = "    proxy_pass http://127.0.0.1:8081/v1/browser;"
	case "hypernode":
		to = "    proxy_pass http://127.0.0.1:" + fmt.Sprintf("%d", b.Settings.hypernodePorts().RUM) + "/v1/browser;"
	case "kubernetes":
		to = "    proxy_pass http://observability." + b.Namespace + ".svc.cluster.local:8081/v1/browser;"
	}
	if err = b.file("agent/nginx-rum.conf", strings.ReplaceAll(string(data), original, to), 0600); err != nil {
		return err
	}
	return b.file("agent/nginx-http.conf", "limit_req_zone $binary_remote_addr zone=observability_rum:1m rate=10r/s;\n", 0600)
}

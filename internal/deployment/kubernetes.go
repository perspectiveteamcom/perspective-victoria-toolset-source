package deployment

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"victoria/internal/configfile"
)

//go:embed templates
var templates embed.FS

func (b bundle) resource(kind string) (object, error) {
	data, err := templates.ReadFile("templates/kubernetes/" + kind + ".json")
	if err != nil {
		return nil, err
	}
	repl := strings.NewReplacer("MODULENAMESPACE", b.Namespace, "MODULEPROJECT", b.Slug, "MODULEENDPOINT", strings.TrimRight(b.Endpoint, "/"), "MODULEPVC", b.LogPVC)
	var doc object
	if err = json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	configfile.ReplaceStrings(doc, repl.Replace)
	return doc, nil
}
func (b bundle) kubernetes(env map[string]string) error {
	var items []object
	for _, name := range []string{"configmap", "service", "service-headless", "statefulset", "networkpolicy"} {
		doc, err := b.resource(name)
		if err != nil {
			return err
		}
		switch name {
		case "configmap":
			data := object{}
			keys := []string{"collector.yaml", "scrape.yml", "php-fpm.conf"}
			for _, key := range keys {
				path := filepath.Join(b.stage, "agent", key)
				value, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				data[key] = string(value)

			}
			doc["data"] = data
		case "statefulset":
			if err = b.pod(doc); err != nil {
				return err
			}
		default:
			spec := child(doc, "spec")
			if name == "networkpolicy" {
				spec = spec["ingress"].([]any)[0].(object)
			}
			spec["ports"] = slices.DeleteFunc(spec["ports"].([]any), func(v any) bool {
				port := v.(object)["port"]
				return (port == float64(9411) && b.Module() != "ObservabilityCompat") || (port == float64(8081) && !b.Has("rum")) || (port == float64(8082) && !b.Has("profiles"))
			})
		}
		items = append(items, doc)
	}
	if err := b.json("agent/kubernetes.json", object{"apiVersion": "v1", "kind": "List", "items": items}); err != nil {
		return err
	}
	patch, err := b.resource("application.patch")
	if err != nil {
		return err
	}
	php := child(child(child(patch, "spec"), "template"), "spec")["containers"].([]any)[0].(object)
	env["OTEL_RESOURCE_ATTRIBUTES"] = strings.ReplaceAll(env["OTEL_RESOURCE_ATTRIBUTES"], "service.instance.id="+b.NodeName, "service.instance.id=$(OBSERVABILITY_POD_NAME)")
	php["env"] = append(php["env"].([]any), envList(env)...)
	return b.json("agent/application.patch.json", patch)
}
func envList(values map[string]string) []any {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	result := make([]any, 0, len(keys))
	for _, k := range keys {
		result = append(result, object{"name": k, "value": values[k]})
	}
	return result
}
func (b bundle) pod(doc object) error {
	pod := child(child(child(doc, "spec"), "template"), "spec")
	vars := b.gatewayEnv()
	delete(vars, "INGEST_TOKEN")
	env := envList(vars)
	env = append(env, object{"name": "INGEST_TOKEN", "valueFrom": object{"secretKeyRef": object{"name": "observability-write", "key": "INGEST_TOKEN"}}})
	var containers []any
	for _, v := range pod["containers"].([]any) {
		c := v.(object)
		name := fmt.Sprint(c["name"])
		if (name == "profile-gateway" && !b.Has("profiles")) || (name == "rum-gateway" && !b.Has("rum")) {
			continue
		}
		svc, err := b.service(name)
		if err != nil {
			return err
		}
		if name == "rum-gateway" || name == "profile-gateway" {
			image, err := b.gatewayImage(name)
			if err != nil {
				return err
			}
			c["image"] = image
		} else {
			c["image"] = svc["image"]
		}
		c["env"] = slices.Concat(env, c["env"].([]any))
		if b.LogPVC == "" {
			c["volumeMounts"] = withoutVolume(c["volumeMounts"], "magento-logs")
		}
		containers = append(containers, c)
	}
	pod["containers"] = containers
	if b.LogPVC == "" {
		pod["volumes"] = withoutVolume(pod["volumes"], "magento-logs")
	}
	return nil
}
func withoutVolume(value any, name string) []any {
	return slices.DeleteFunc(value.([]any), func(v any) bool { return v.(object)["name"] == name })
}

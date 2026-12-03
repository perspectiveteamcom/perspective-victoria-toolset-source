package deployment

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
)

const SharedSyntheticCompose = "compose.synthetic.yaml"
const SharedSyntheticConfig = ".local/synthetic/compose.yaml"

func RenderSharedSynthetic(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: observability render-shared-synthetic BUNDLE [BUNDLE ...]")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	return WriteSharedSynthetic(root, args)
}

func WriteSharedSynthetic(root string, bundles []string) error {
	projects := []object{}
	seen := map[string]bool{}
	pipelines, environment := object{}, object{}
	collector := object{
		"receivers": object{}, "processors": object{}, "exporters": object{},
		"extensions": object{"file_storage": object{"directory": "/var/lib/otelcol"}},
		"service":    object{"extensions": []string{"file_storage"}, "pipelines": pipelines},
	}
	for i, bundle := range bundles {
		if !filepath.IsAbs(bundle) {
			bundle = filepath.Join(root, bundle)
		}
		slug, account, err := storefrontTenant(root, bundle)
		if err != nil {
			return err
		}
		if seen[slug] {
			return fmt.Errorf("multiple active browser bundles for %s", slug)
		}
		seen[slug] = true
		path := filepath.Join(bundle, "central")
		browser, err := configfile.Read(filepath.Join(path, "synthetic.json"))
		if err != nil {
			return err
		}
		if browser["connectHost"] != nil {
			return fmt.Errorf("shared browser requires normal DNS for %s", slug)
		}
		port := 4318 + i
		browser["collector"] = fmt.Sprintf("http://synthetic-collector:%d", port)
		auth, err := os.ReadFile(filepath.Join(path, "synthetic-auth.env"))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		projects = append(projects, object{"config": browser, "auth": string(auth)})
		tenant, err := configfile.Read(filepath.Join(root, "secrets/tenants", slug+".json"))
		if err != nil {
			return err
		}
		token, _ := tenant["ingest_token"].(string)
		if token == "" {
			return fmt.Errorf("missing synthetic write token for %s", slug)
		}
		variable := "INGEST_TOKEN_" + account
		environment[variable] = token
		conf, err := configfile.ReadYAML(filepath.Join(path, "synthetic-collector.yaml"))
		if err != nil {
			return err
		}
		if err = addSyntheticPipelines(collector, pipelines, conf, slug, variable, port); err != nil {
			return err
		}
	}
	browser, err := json.MarshalIndent(object{"projects": projects}, "", "  ")
	if err != nil {
		return err
	}
	otel, err := configfile.MarshalYAML(collector)
	if err != nil {
		return err
	}
	browserFile := filepath.Join(root, ".local/synthetic/browser.json")
	if err = os.MkdirAll(filepath.Dir(browserFile), 0700); err != nil {
		return err
	}
	// The browser runs as a non-root user in a read-only container. Compose
	// mounts this file from a host directory that only the operator can enter.
	if err = configfile.Write(browserFile, append(browser, '\n'), 0644); err != nil {
		return err
	}
	browserKey := fmt.Sprintf("synthetic-browser-%x", sha256.Sum256(browser))[:35]
	collectorKey := fmt.Sprintf("synthetic-collector-%x", sha256.Sum256(otel))[:36]
	configs := object{
		browserKey:   object{"file": browserFile},
		collectorKey: object{"content": strings.ReplaceAll(string(otel), "$", "$$")},
	}
	services := object{
		"synthetic":           object{"configs": []object{{"source": browserKey, "target": "/app/config.json"}}},
		"synthetic-collector": object{"configs": []object{{"source": collectorKey, "target": "/etc/otel/config.yaml"}}},
	}
	if len(projects) == 0 {
		for _, service := range services {
			service.(object)["profiles"] = []string{"no-synthetic-targets"}
		}
	}
	services["synthetic-collector"].(object)["environment"] = environment
	data, err := configfile.MarshalYAML(object{"configs": configs, "services": services})
	if err != nil {
		return err
	}
	return configfile.Write(filepath.Join(root, SharedSyntheticConfig), data, 0600)
}

func addSyntheticPipelines(target, pipes, source object, slug, tokenVariable string, port int) error {
	// Namespace each component so store attributes, credentials and persistent
	// exporter queues stay scoped to the original project.
	ids := map[string]string{}
	for _, section := range []string{"receivers", "processors", "exporters"} {
		defs, ok := source[section].(object)
		if !ok {
			return fmt.Errorf("missing %s in synthetic collector config for %s", section, slug)
		}
		for name, raw := range defs {
			component, ok := raw.(object)
			if !ok {
				return fmt.Errorf("invalid synthetic component %s for %s", name, slug)
			}
			kind, suffix, _ := strings.Cut(name, "/")
			id := kind + "/" + slug
			if suffix != "" {
				id += "_" + suffix
			}
			ids[name] = id
			target[section].(object)[id] = component
			switch {
			case section == "receivers" && name == "otlp":
				if err := set(component, fmt.Sprintf("0.0.0.0:%d", port), "protocols", "http", "endpoint"); err != nil {
					return err
				}
			case section == "processors" && name == "memory_limiter":
				component["limit_mib"] = 384
			case section == "exporters":
				configfile.ReplaceStrings(component, func(value string) string {
					return strings.ReplaceAll(value, "${env:INGEST_TOKEN}", "${env:"+tokenVariable+"}")
				})
			}
		}
	}
	service, _ := source["service"].(object)
	groups, ok := service["pipelines"].(object)
	if !ok {
		return fmt.Errorf("missing synthetic pipelines for %s", slug)
	}
	for signal, raw := range groups {
		pipeline, ok := raw.(object)
		if !ok {
			return fmt.Errorf("invalid synthetic pipeline for %s", slug)
		}
		for _, kind := range []string{"receivers", "processors", "exporters"} {
			components, ok := pipeline[kind].([]any)
			if !ok {
				return fmt.Errorf("invalid synthetic pipeline %s for %s", kind, slug)
			}
			for i, component := range components {
				id := ids[fmt.Sprint(component)]
				if id == "" {
					return fmt.Errorf("unknown synthetic component %s for %s", component, slug)
				}
				components[i] = id
			}
		}
		kind, suffix, _ := strings.Cut(signal, "/")
		name := kind + "/" + slug
		if suffix != "" {
			name += "_" + suffix
		}
		pipes[name] = pipeline
	}
	return nil
}

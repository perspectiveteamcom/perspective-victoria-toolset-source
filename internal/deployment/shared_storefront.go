package deployment

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
)

const SharedStorefrontCompose = "compose.storefront.yaml"
const SharedStorefrontConfig = ".local/storefront/compose.yaml"

func RenderSharedStorefront(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: observability render-shared-storefront BUNDLE [BUNDLE ...]")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	if err = WriteSharedStorefront(root, args); err != nil {
		return err
	}
	fmt.Println("Rendered", SharedStorefrontConfig)
	return nil
}

// WriteSharedStorefront compiles the active bundles into one Compose override.
// The shared writer uses the trusted backend network. Tenant IDs come from the
// central registry and are forced onto samples after target relabeling.
func WriteSharedStorefront(root string, bundles []string) error {
	modules, seen := object{}, map[string]bool{}
	jobs := []object{}
	for _, bundle := range bundles {
		if !filepath.IsAbs(bundle) {
			bundle = filepath.Join(root, bundle)
		}
		slug, account, err := storefrontTenant(root, bundle)
		if err != nil {
			return err
		}
		if seen[slug] {
			return fmt.Errorf("multiple active storefront bundles for %s", slug)
		}
		seen[slug] = true
		probe, err := configfile.ReadYAML(filepath.Join(bundle, "central/blackbox-storefront.yml"))
		if err != nil {
			return err
		}
		definitions, ok := probe["modules"].(object)
		if !ok || len(definitions) == 0 {
			return fmt.Errorf("invalid storefront modules for %s", slug)
		}
		prefix := slug + "-"
		for name, definition := range definitions {
			modules[prefix+name] = definition
		}
		scrape, err := configfile.ReadYAML(filepath.Join(bundle, "central/scrape-storefront.yml"))
		if err != nil {
			return err
		}
		global, _ := scrape["global"].(object)
		labels, _ := global["external_labels"].(object)
		environment, _ := labels["environment"].(string)
		configs, ok := scrape["scrape_configs"].([]any)
		if !ok || len(configs) != 1 {
			return fmt.Errorf("expected one storefront scrape job for %s", slug)
		}
		job, ok := configs[0].(object)
		if !ok || job["job_name"] != "observability-storefront" || environment == "" {
			return fmt.Errorf("invalid storefront scrape job for %s", slug)
		}
		rules, _ := job["relabel_configs"].([]any)
		job["relabel_configs"] = append(rules,
			object{"source_labels": []string{"__param_module"}, "target_label": "__param_module", "replacement": prefix + "$1"},
			object{"target_label": "__address__", "replacement": "storefront-probe:9115"})
		// vmagent requires unique job names. Restore the existing job label so
		// dashboards, alerts and historical series keep the same selectors.
		job["job_name"] = "observability-storefront-" + slug
		metricRules, _ := job["metric_relabel_configs"].([]any)
		job["metric_relabel_configs"] = append(metricRules,
			object{"target_label": "job", "replacement": "observability-storefront"},
			object{"target_label": "project", "replacement": slug},
			object{"target_label": "environment", "replacement": environment},
			object{"target_label": "vm_account_id", "replacement": account},
			object{"target_label": "vm_project_id", "replacement": "0"})
		// Automatically generated up/scrape_* metrics skip metric relabeling.
		job["relabel_configs"] = append(job["relabel_configs"].([]any),
			object{"target_label": "job", "replacement": "observability-storefront"},
			object{"target_label": "project", "replacement": slug},
			object{"target_label": "environment", "replacement": environment},
			object{"target_label": "vm_account_id", "replacement": account},
			object{"target_label": "vm_project_id", "replacement": "0"})
		for _, key := range []string{"scrape_interval", "scrape_timeout"} {
			if _, exists := job[key]; !exists && global[key] != nil {
				job[key] = global[key]
			}
		}
		jobs = append(jobs, job)
	}
	configs, services := object{}, object{}
	for _, entry := range []struct {
		service, target string
		data            object
	}{
		{"storefront-probe", "/etc/blackbox/config.yml", object{"modules": modules}},
		{"storefront-vmagent", "/etc/vmagent/scrape.yml", object{"scrape_configs": jobs}},
	} {
		data, err := configfile.MarshalYAML(entry.data)
		if err != nil {
			return err
		}
		name := fmt.Sprintf("%s-%x", entry.service, sha256.Sum256(data))[:len(entry.service)+17]
		configs[name] = object{"content": strings.ReplaceAll(string(data), "$", "$$")}
		services[entry.service] = object{"configs": []object{{"source": name, "target": entry.target}}}
	}
	document, err := configfile.MarshalYAML(object{"configs": configs, "services": services})
	if err != nil {
		return err
	}
	return configfile.Write(filepath.Join(root, SharedStorefrontConfig), document, 0600)
}

var storefrontSlug = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)

func storefrontTenant(root, bundle string) (string, string, error) {
	metadata, err := configfile.Read(filepath.Join(bundle, "agent/deployment.json"))
	if err != nil {
		return "", "", err
	}
	slug, _ := metadata["project"].(string)
	if !storefrontSlug.MatchString(slug) {
		return "", "", fmt.Errorf("invalid storefront project in %s", bundle)
	}
	tenant, err := configfile.Read(filepath.Join(root, "secrets/tenants", slug+".json"))
	if err != nil {
		return "", "", err
	}
	account := fmt.Sprint(tenant["account"])
	id, err := strconv.ParseUint(account, 10, 32)
	if err != nil || id < 2 || tenant["slug"] != slug || fmt.Sprint(tenant["project_id"]) != "0" {
		return "", "", fmt.Errorf("invalid storefront tenant for %s", slug)
	}
	return slug, account, nil
}

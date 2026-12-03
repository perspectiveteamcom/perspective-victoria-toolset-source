package deployment

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
)

const SharedProjectAlertsCompose = "compose.project-alerts.yaml"
const SharedProjectAlertsConfig = ".local/project-alerts/compose.yaml"

func RenderSharedProjectAlerts(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: observability render-shared-project-alerts BUNDLE [BUNDLE ...]")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	return WriteSharedProjectAlerts(root, args)
}

func WriteSharedProjectAlerts(root string, bundles []string) error {
	configs := object{}
	mounts := []object{}
	seen := map[string]bool{}
	for _, bundle := range bundles {
		if !filepath.IsAbs(bundle) {
			bundle = filepath.Join(root, bundle)
		}
		slug, account, err := storefrontTenant(root, bundle)
		if err != nil {
			return err
		}
		if seen[slug] {
			return fmt.Errorf("multiple active alert bundles for %s", slug)
		}
		seen[slug] = true
		alerts, err := configfile.ReadYAML(filepath.Join(bundle, "central/alerts.yml"))
		if err != nil {
			return err
		}
		definitions, ok := alerts["groups"].([]any)
		if !ok {
			return fmt.Errorf("invalid alert groups for %s", slug)
		}
		groups := []object{}
		for _, raw := range definitions {
			group, ok := raw.(object)
			if !ok {
				return fmt.Errorf("invalid alert group for %s", slug)
			}
			name, _ := group["name"].(string)
			if name == "" || group["type"] != nil && group["type"] != "prometheus" {
				return fmt.Errorf("invalid Prometheus alert group for %s", slug)
			}
			params, _ := group["params"].(object)
			if params == nil {
				params = object{}
				group["params"] = params
			}
			// A bundle cannot override tenant selection in the shared evaluator.
			if params["extra_label"] != nil || params["extra_filters[]"] != nil {
				return fmt.Errorf("tenant query filters are reserved in %s/%s", slug, name)
			}
			params["extra_label"] = []string{"vm_account_id=" + account, "vm_project_id=0"}
			rules, ok := group["rules"].([]any)
			if !ok {
				return fmt.Errorf("invalid rules in %s/%s", slug, name)
			}
			for _, raw := range rules {
				rule, ok := raw.(object)
				if !ok {
					return fmt.Errorf("invalid rule in %s/%s", slug, name)
				}
				labels, _ := rule["labels"].(object)
				if labels == nil {
					labels = object{}
					rule["labels"] = labels
				}
				labels["vm_account_id"] = account
				labels["vm_project_id"] = "0"
			}
			groups = append(groups, group)
		}
		rules, err := configfile.MarshalYAML(object{"groups": groups})
		if err != nil {
			return err
		}
		name := fmt.Sprintf("project-alerts-%x", sha256.Sum256(rules))[:31]
		configs[name] = object{"content": strings.ReplaceAll(string(rules), "$", "$$")}
		mounts = append(mounts, object{"source": name, "target": "/etc/vmalert/projects/" + slug + ".yml"})
	}
	if len(mounts) == 0 {
		// vmalert requires at least one file matching -rule.
		configs["project-alerts-empty"] = object{"content": "groups: []\n"}
		mounts = append(mounts, object{"source": "project-alerts-empty", "target": "/etc/vmalert/projects/empty.yml"})
	}
	config, err := configfile.MarshalYAML(object{
		"configs":  configs,
		"services": object{"project-vmalert": object{"configs": mounts}},
	})
	if err != nil {
		return err
	}
	return configfile.Write(filepath.Join(root, SharedProjectAlertsConfig), config, 0600)
}

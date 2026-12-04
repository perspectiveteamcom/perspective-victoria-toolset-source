package grafana

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"victoria/internal/configfile"
)

func DatasourceUIDs(value any, visit func(string)) {
	switch v := value.(type) {
	case object:
		if v["type"] == "datasource" {
			if uid := str(obj(v["current"])["value"]); uid != "" {
				visit(uid)
			}
		}
		for key, x := range v {
			if (key == "uid" || key == "datasourceUid") && str(x) != "" {
				visit(str(x))
			} else {
				DatasourceUIDs(x, visit)
			}
		}
	case []any:
		for _, x := range v {
			DatasourceUIDs(x, visit)
		}
	}
}

func saveDashboard(path string, data object) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0755); err != nil {
		return err
	}
	return configfile.JSON(path, data, 0644)
}

func sourceOwners(base string) (map[string]string, error) {
	files, err := filepath.Glob(filepath.Join(base, "provisioning/datasources/*.y*ml"))
	if err != nil {
		return nil, err
	}
	owners := map[string]string{}
	for _, file := range files {
		project := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
		if !slug.MatchString(project) {
			continue
		}
		data, err := configfile.Read(file)
		if err != nil {
			return nil, err
		}
		for _, v := range list(data["datasources"]) {
			uid := str(obj(v)["uid"])
			if uid != "" {
				owners[uid] = project
			}
		}
	}
	return owners, nil
}

type candidate struct {
	flat      bool
	target    string
	dashboard object
}

// InstallOperationsDashboards copies central dashboards into the existing
// file provider, so they are available before any project is onboarded.
func InstallOperationsDashboards(root string) error {
	pattern := filepath.Join(root, "config/grafana/dashboards/operations", "*.json")
	files, err := filepath.Glob(pattern)
	if err != nil {
		return err
	}
	directory := filepath.Join(root, "config/grafana-central/dashboards/Operations")
	for _, source := range files {
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		path := filepath.Join(directory, filepath.Base(source))
		current, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if !bytes.Equal(current, data) {
			if err := configfile.Write(path, data, 0644); err != nil {
				return err
			}
		}
	}
	return nil
}

func Organize(root string) error {
	if err := InstallOperationsDashboards(root); err != nil {
		return err
	}
	base := filepath.Join(root, "config/grafana-central")
	directory := filepath.Join(base, "dashboards")
	if err := os.MkdirAll(directory, 0755); err != nil {
		return err
	}
	if err := os.Chmod(directory, 0755); err != nil {
		return err
	}
	owners, err := sourceOwners(base)
	if err != nil {
		return err
	}
	existing := map[string]object{}
	chosen := map[string]candidate{}
	err = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || filepath.Ext(path) != ".json" {
			return nil
		}
		d, err := configfile.Read(path)
		if err != nil {
			return err
		}
		existing[path] = d
		uid := str(d["uid"])
		if uid == "" {
			return nil
		}
		projects := map[string]bool{}
		DatasourceUIDs(d, func(value string) {
			if p, ok := owners[value]; ok {
				projects[p] = true
			}
		})
		if len(projects) != 1 {
			return nil
		}
		var project string
		for project = range projects {
		}
		name := filepath.Base(path)
		for _, kind := range kinds {
			if strings.HasSuffix(uid, "-"+kind) {
				name = kind + ".json"
				// Keep the current document intact for the change comparison.
				copy := object{}
				for k, v := range d {
					copy[k] = v
				}
				d = copy
				d["title"] = title(kind)
				break
			}
		}
		flat := filepath.Dir(path) == directory
		if prev, ok := chosen[uid]; !ok || (flat && !prev.flat) {
			chosen[uid] = candidate{flat, filepath.Join(directory, project, name), d}
		}
		return nil
	})
	if err != nil {
		return err
	}
	targets := map[string]object{}
	for uid, c := range chosen {
		if prev := targets[c.target]; prev != nil && prev["uid"] != uid {
			return fmt.Errorf("conflicting dashboards for %s", c.target)
		}
		targets[c.target] = c.dashboard
	}
	writes := map[string]object{}
	var removed []string
	backupFiles := map[string]bool{}
	for path, d := range targets {
		if !reflect.DeepEqual(existing[path], d) {
			writes[path] = d
			backupFiles[path] = true
		}
	}
	for path, d := range existing {
		if _, ok := chosen[str(d["uid"])]; ok && targets[path] == nil {
			removed = append(removed, path)
			backupFiles[path] = true
		}
	}
	provider := filepath.Join(base, "provisioning/dashboards/default.yml")
	template, err := os.ReadFile(filepath.Join(root, "config/grafana/provisioning/dashboards/default.yml"))
	if err != nil {
		return err
	}
	current, err := os.ReadFile(provider)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	changed := !bytes.Equal(current, template)
	if !changed && len(backupFiles) == 0 {
		return nil
	}
	backupFiles[provider] = true
	backup := filepath.Join(root, ".local/upgrades", "grafana-folders-"+time.Now().UTC().Format("20060102T150405.000000000Z"))
	for path := range backupFiles {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if err = configfile.Write(filepath.Join(backup, relative), data, 0600); err != nil {
			return err
		}
	}
	for path, d := range writes {
		if err = saveDashboard(path, d); err != nil {
			return err
		}
	}
	for _, path := range removed {
		if err = os.Remove(path); err != nil {
			return err
		}
	}
	if changed {
		if err = configfile.Write(provider, template, 0644); err != nil {
			return err
		}
	}
	fmt.Println("Project dashboard folders prepared. Backup:", backup)
	return nil
}

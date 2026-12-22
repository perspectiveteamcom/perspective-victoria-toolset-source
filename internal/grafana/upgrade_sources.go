package grafana

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"victoria/internal/configfile"
)

func (u upgrade) source(path string) error {
	d, err := configfile.ReadYAML(path)
	if err != nil {
		return err
	}
	restoreDatasourceInteger(d, "apiVersion")
	for _, v := range list(d["deleteDatasources"]) {
		restoreDatasourceInteger(obj(v), "orgId")
	}
	slug := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if u.mode(path) == 0600 {
		rel, err := filepath.Rel(filepath.Join(u.root, "projects"), path)
		if err != nil {
			return err
		}
		slug = strings.Split(rel, string(os.PathSeparator))[0]
	}
	account := ""
	registry, err := configfile.Read(filepath.Join(u.root, "secrets/tenants", slug+".json"))
	if err == nil {
		account = fmt.Sprint(registry["account"])
	} else if !os.IsNotExist(err) {
		return err
	} else if slug == "operations" {
		account = "1"
	}
	variable := "OBSERVABILITY_READ_" + strings.ToUpper(strings.ReplaceAll(slug, "-", "_"))
	direct := map[string]string{"http://victorialogs:9428": "http://vmauth:8427/logs", "http://victoriatraces:10428/select/jaeger": "http://vmauth:8427/traces/select/jaeger"}
	for _, v := range list(d["datasources"]) {
		src := obj(v)
		restoreDatasourceInteger(src, "orgId")
		restoreDatasourceInteger(src, "version")
		url, known := direct[str(src["url"])]
		data, secure := obj(src["jsonData"]), obj(src["secureJsonData"])
		if known && account != "" && u.readVars[variable] && data["httpHeaderName1"] == "AccountID" && data["httpHeaderName2"] == "ProjectID" && fmt.Sprint(secure["httpHeaderValue1"]) == account && fmt.Sprint(secure["httpHeaderValue2"]) == "0" {
			src["url"] = url
			data["httpHeaderName1"] = "Authorization"
			delete(data, "httpHeaderName2")
			secure["httpHeaderValue1"] = "Bearer ${" + variable + "}"
			delete(secure, "httpHeaderValue2")
		}
		ConfigureSource(src)
		if src["type"] == "jaeger" {
			prefix := strings.TrimSuffix(str(src["uid"]), "-traces")
			for _, kind := range []string{"metrics", "logs", "traces", "profiles"} {
				u.prefixes[prefix+"-"+kind] = prefix
			}
		}
	}
	return u.save(path, d)
}

// Older upgrades could write JSON numbers as quoted YAML strings.
func restoreDatasourceInteger(d object, key string) {
	if raw, ok := d[key].(string); ok {
		if value, err := strconv.ParseInt(raw, 10, 64); err == nil {
			d[key] = value
		}
	}
}

func (u upgrade) dashboard(path string) error {
	d, err := configfile.Read(path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !json.Valid(data) {
		if err = u.restoreDashboardNumbers(path, d); err != nil {
			return err
		}
	}
	uid := str(d["uid"])
	used := map[string]bool{}
	DatasourceUIDs(d, func(s string) {
		if prefix, ok := u.prefixes[s]; ok {
			used[prefix] = true
		}
	})
	if strings.HasSuffix(uid, "-jaeger") && len(used) > 0 {
		if err = u.preserve(path, data); err != nil {
			return err
		}
		return os.Remove(path)
	}
	for _, kind := range kinds {
		if strings.HasSuffix(uid, "-"+kind) {
			prefix := strings.TrimSuffix(uid, "-"+kind)
			if len(used) == 1 {
				for prefix = range used {
				}
			}
			ConfigureNavigation(d, prefix)
			return u.save(path, d)
		}
	}
	return nil
}

// Earlier upgrades wrote YAML over dashboard JSON files. Recover the types of
// matching numbers from the latest original JSON in the wizard's backups.
func (u upgrade) restoreDashboardNumbers(path string, d object) error {
	relative, err := filepath.Rel(u.root, path)
	if err != nil {
		return err
	}
	dir := filepath.Join(u.root, ".local", "upgrades")
	backups, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	uid := str(d["uid"])
	for i := len(backups) - 1; i >= 0; i-- {
		backup := backups[i]
		if !backup.IsDir() || !strings.HasPrefix(backup.Name(), "jaeger-") {
			continue
		}
		original, err := os.ReadFile(filepath.Join(dir, backup.Name(), relative))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		var previous object
		decoder := json.NewDecoder(bytes.NewReader(original))
		decoder.UseNumber()
		if uid != "" && json.Valid(original) && decoder.Decode(&previous) == nil && str(previous["uid"]) == uid {
			restoreMatchingNumbers(d, previous)
			return nil
		}
	}
	return nil
}

func restoreMatchingNumbers(current, previous any) any {
	switch old := previous.(type) {
	case object:
		if fields, ok := current.(object); ok {
			for key, value := range fields {
				fields[key] = restoreMatchingNumbers(value, old[key])
			}
		}
	case []any:
		if items, ok := current.([]any); ok && len(items) == len(old) {
			for i, value := range items {
				items[i] = restoreMatchingNumbers(value, old[i])
			}
		}
	case json.Number:
		if value, ok := current.(string); ok && value == old.String() {
			return old
		}
	}
	return current
}

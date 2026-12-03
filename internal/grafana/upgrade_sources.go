package grafana

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"victoria/internal/configfile"
)

func (u upgrade) source(path string) error {
	d, err := configfile.Read(path)
	if err != nil {
		return err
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
func (u upgrade) dashboard(path string) error {
	d, err := configfile.Read(path)
	if err != nil {
		return err
	}
	uid := str(d["uid"])
	used := map[string]bool{}
	DatasourceUIDs(d, func(s string) {
		if prefix, ok := u.prefixes[s]; ok {
			used[prefix] = true
		}
	})
	if strings.HasSuffix(uid, "-jaeger") && len(used) > 0 {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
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

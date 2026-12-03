package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type record = map[string]any

func final(r record) bool { return r["status"] == "committed" || r["status"] == "rolled_back" }
func validStatus(s string) bool {
	return slices.Contains([]string{"committed", "rolled_back", "applying", "rolling_back"}, s)
}
func Pending(state string) ([]record, error) {
	paths, err := filepath.Glob(filepath.Join(state, "backups", "*", "deployment.json"))
	if err != nil {
		return nil, err
	}
	result := []record{}
	for _, path := range paths {
		info, err := os.Lstat(filepath.Dir(path))
		if err != nil || !info.IsDir() {
			return nil, errors.New("deployment journal directory must not be a symbolic link")
		}
		var r record
		if err := read(path, &r); err != nil {
			return nil, err
		}
		status, _ := r["status"].(string)
		if r["schema"] != float64(1) || !validStatus(status) || r["backup"] != filepath.Dir(path) {
			return nil, fmt.Errorf("invalid deployment journal: %s", path)
		}
		if !final(r) {
			result = append(result, r)
		}
	}
	return result, nil
}
func Guard(state string) error {
	records, err := Pending(state)
	if err != nil || len(records) == 0 {
		return err
	}
	paths := []string{}
	rabbit := true
	for _, r := range records {
		paths = append(paths, r["backup"].(string))
		rabbit = rabbit && r["kind"] == "rabbitmq_prepare"
	}
	message := "Незавершений deployment"
	if rabbit {
		message = "Незавершена підготовка RabbitMQ"
	}
	return fmt.Errorf("%s: %s. Запустіть --recovery-report перед новою підготовкою", message, strings.Join(paths, ", "))
}
func verifySnapshot(root, name string, expected any) bool {
	if !filepath.IsLocal(name) || name != filepath.Clean(name) {
		return false
	}
	path := filepath.Join(root, name)
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil || dir != filepath.Dir(path) {
		return false
	}
	sum, err := hash(path)
	return err == nil && sum == expected
}
func Report(state string, out io.Writer) error {
	records, err := Pending(state)
	if err != nil {
		return err
	}
	result := []record{}
	for _, r := range records {
		hashes, _ := r["snapshot_sha256"].(map[string]any)
		checks := map[string]bool{}
		for name, expected := range hashes {
			checks[name] = verifySnapshot(r["backup"].(string), name, expected)
		}
		kind := r["kind"]
		if kind == nil {
			kind = "unknown"
		}
		result = append(result, record{"backup": r["backup"], "status": r["status"], "kind": kind, "last_attempted_phase": r["phase"], "started_at": r["started_at"], "updated_at": r["updated_at"], "snapshot_ready": r["snapshot_ready"], "snapshot_checks": checks})
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(record{"pending": result, "read_only": true, "instruction": "Фаза означає спробу операції, не її успіх. Збережіть backup. Не запускайте snapshots як скрипти. Для підготовки RabbitMQ або підтримуваного isolated deployment використайте --recover з тим самим комплектом: майстер перевірить receipts перед змінами."})
}

var phaseName = regexp.MustCompile("^[a-z][a-z0-9-]{0,79}$")

func Step(dir, status, phase string, flags []string) error {
	path := filepath.Join(dir, "deployment.json")
	var r record
	if err := read(path, &r); err != nil {
		return err
	}
	if !validStatus(status) || !phaseName.MatchString(phase) || final(r) || (r["status"] == "rolling_back" && status != "rolling_back" && status != "rolled_back") {
		return errors.New("invalid deployment checkpoint or transition")
	}
	history, ok := r["history"].([]any)
	if !ok {
		return errors.New("invalid journal history")
	}
	evidence, _ := r["evidence_sha256"].(map[string]any)
	for _, name := range strings.Fields("release-plan.json release-active-consumers cron-retention-before.json browser-config-before.json") {
		source := filepath.Join(dir, name)
		if !exists(source) {
			continue
		}
		sha, err := hash(source)
		if err != nil {
			return err
		}
		if evidence == nil {
			evidence = map[string]any{}
			r["evidence_sha256"] = evidence
		}
		if old, ok := evidence[name]; ok && old != sha {
			return errors.New("transaction evidence changed: " + name)
		}
		evidence[name] = sha
	}
	allowed := strings.Fields("SERVICES_CHANGED ISOLATED_CHANGED NGINX_CHANGED ISOLATED_WAS_ACTIVE ISOLATED_WAS_ENABLED RELEASE_SWITCHED RELEASE_RUNNERS_PAUSED")
	values, _ := r["flags"].(map[string]any)
	for _, f := range flags {
		k, v, ok := strings.Cut(f, "=")
		if !ok || !slices.Contains(allowed, k) || (v != "0" && v != "1") {
			return errors.New("invalid recovery flag")
		}
		if values == nil {
			values = map[string]any{}
			r["flags"] = values
		}
		values[k] = int(v[0] - '0')
	}
	if err := SyncTree(dir); err != nil {
		return err
	}
	if status == "committed" || status == "rolled_back" {
		state := filepath.Dir(filepath.Dir(dir))
		settings := filepath.Join(state, "settings.json")
		if exists(settings) {
			if err := syncPath(settings); err != nil {
				return err
			}
		}
		if err := syncPath(state); err != nil {
			return err
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	r["updated_at"] = now
	r["status"] = status
	r["phase"] = phase
	r["history"] = append(history, record{"at": now, "status": status, "phase": phase})
	return Durable(path, r)
}

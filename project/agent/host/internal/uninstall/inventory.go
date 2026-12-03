package uninstall

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type object = map[string]any
type inventory struct {
	project, settings                 string
	config                            object
	warnings                          []string
	items, edits, shared, application []object
	units                             []string
}

const fields = "magento_root user agent_root state_root bin_dir log_root agent_user agent_group php_bin php_version fpm_bin fpm_service fpm_pool fpm_pool_dir fpm_config cli_ini_dir fpm_ini_dir consumers supervisor_config supervisor_groups nginx_main nginx_vhost nginx_status_mode nginx_status_port nginx_status_file rabbitmq_mode rabbitmq_service rabbitmq_config rabbitmq_port features metric_services mysql_user prepared finished tracing_provider fpm_mode isolated_fpm_listen runtime_applied signals_verified release_candidate cron_metrics cron_db_user cron_db_host cron_db_tcp cron_db_name cron_table_prefix"

func read(path string, warnings *[]string) any {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	var v any
	if err == nil {
		err = json.Unmarshal(data, &v)
	}
	if err != nil {
		*warnings = append(*warnings, "Не вдалося прочитати JSON: "+path)
		return nil
	}
	return v
}
func record(path, role string) object {
	out := object{"path": filepath.Clean(path), "role": role}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			out["present"] = false
		} else {
			out["present"] = "невідомо: немає доступу"
		}
		return out
	}
	st := info.Sys().(*syscall.Stat_t)
	out["present"] = true
	out["symlink"] = info.Mode()&os.ModeSymlink != 0
	out["uid"] = st.Uid
	out["gid"] = st.Gid
	out["mode"] = fmt.Sprintf("0o%o", st.Mode&07777)
	return out
}
func exists(path string) bool              { _, err := os.Stat(path); return err == nil }
func (i *inventory) value(k string) string { s, _ := i.config[k].(string); return s }
func (i *inventory) item(k, suffix, role string) {
	if dir := i.value(k); dir != "" {
		i.items = append(i.items, record(filepath.Join(dir, suffix), role))
	}
}
func (i *inventory) receipts() {
	dir := filepath.Dir(i.settings)
	statusFile := i.value("nginx_status_file")
	receipt := filepath.Join(dir, "nginx-status.json")
	r, _ := read(receipt, &i.warnings).(object)
	if r["project"] == i.project {
		if path, ok := r["path"].(string); ok && path != "" {
			statusFile = path
		}
	}
	if filepath.IsAbs(statusFile) {
		i.items = append(i.items, record(statusFile, "Приватний Nginx status: спочатку вручну від’єднати http-status include і перевірити reload; файл не видаляється скриптом"))
	}
	if exists(receipt) {
		i.items = append(i.items, record(receipt, "Receipt Nginx status; зберегти до ручного від’єднання endpoint"))
	}
	receipt = filepath.Join(dir, "rabbitmq.json")
	r, _ = read(receipt, &i.warnings).(object)
	if r["project"] == i.project {
		for _, k := range []string{"config", "plugins_file"} {
			if path, ok := r[k].(string); ok && filepath.IsAbs(path) {
				i.edits = append(i.edits, record(path, "Спільна конфігурація RabbitMQ: переглянути власний блок/plugin вручну; увесь файл не видаляти"))
			}
		}
		i.items = append(i.items, record(receipt, "Receipt RabbitMQ; зберегти до ручної перевірки стану брокера"))
	}
}
func (i *inventory) sharedFiles() {
	var wrapper any
	if agent := i.value("agent_root"); agent != "" {
		wrapper = filepath.Join(agent, "run-with-telemetry")
	}
	for _, key := range []string{"nginx_main", "nginx_vhost", "supervisor_config"} {
		path := i.value(key)
		if path == "" {
			continue
		}
		entry := record(path, "Спільний файл: редагувати лише блок або команду цього проєкту")
		data, err := os.ReadFile(path)
		if err == nil {
			entry["project_marker_count"] = strings.Count(string(data), "# observability "+i.project+" ")
			entry["wrapper_reference_count"] = nil
			if w, ok := wrapper.(string); ok {
				entry["wrapper_reference_count"] = strings.Count(string(data), w)
			}
		} else {
			entry["references"] = "не перевірено"
		}
		entry["setting"] = key
		i.edits = append(i.edits, entry)
	}
	if user := i.value("user"); user != "" {
		i.edits = append(i.edits, object{"role": "Crontab користувача; зберегти Magento cron та інші завдання", "user": user, "wrapper": wrapper})
	}
	if path := i.value("log_root"); path != "" {
		i.edits = append(i.edits, record(path, "Журнали Magento зберегти; вручну переглянути додані ACL"))
	}
	if dir := i.value("bin_dir"); dir != "" {
		for _, name := range strings.Fields("otelcol-contrib vmagent-prod node_exporter redis_exporter mysqld_exporter php-fpm_exporter elasticsearch_exporter blackbox_exporter") {
			i.shared = append(i.shared, record(filepath.Join(dir, name), "Спільний бінарник; не є виключною власністю цього проєкту"))
		}
	}
}
func (i *inventory) backups() []string {
	paths := []string{}
	base := filepath.Join(filepath.Dir(i.settings), "backups")
	entries, err := os.ReadDir(base)
	if err != nil && !os.IsNotExist(err) {
		i.warnings = append(i.warnings, "Резервні копії недоступні; запустіть звіт через sudo для повної інвентаризації.")
	}
	for _, e := range entries {
		p := filepath.Join(base, e.Name())
		st, err := os.Stat(p)
		if err == nil && st.IsDir() {
			paths = append(paths, p)
		}
	}
	return paths
}
func inspect(project, settings, source string) (object, error) {
	i := inventory{project: project, settings: settings, config: object{}, warnings: []string{}, items: []object{}, edits: []object{}, shared: []object{}, application: []object{}}
	saved := read(settings, &i.warnings)
	deployment, _ := read(filepath.Join(source, "deployment.json"), &i.warnings).(object)
	if deployment["project"] == project {
		i.config = deployment
	}
	if saved != nil {
		m, ok := saved.(object)
		if !ok || m["project"] != project {
			return nil, errors.New("Проєкт у settings.json не збігається з обраним проєктом.")
		}
		for k, v := range m {
			i.config[k] = v
		}
	} else {
		i.warnings = append(i.warnings, "settings.json відсутній або недоступний. Звіт неповний; невідомі шляхи не вгадуються.")
	}
	values := object{}
	for _, k := range strings.Fields(fields) {
		if v, ok := i.config[k]; ok {
			values[k] = v
		}
	}
	i.item("agent_root", "", "Комплект агентів і токен запису; після від’єднання процесів")
	if i.value("cron_metrics") == "yes" {
		i.item("agent_root", "cron-db-password", "Приватний пароль SQL reader; не показувати вміст, видаляти вручну після від’єднання Collector")
	}
	i.item("state_root", "", "Черги: зберегти до завершення доставки або свідомо відкинути вручну")
	i.items = append(i.items, record(filepath.Dir(settings), "Стан майстра й резервні копії; прибирають останніми"))
	i.receipts()
	i.item("fpm_pool_dir", "zz-observability-"+project+".conf", "Оточення лише вибраного пулу FPM")
	i.item("fpm_pool_dir", "zz-observability-status-"+project+".conf", "Status listener пулу FPM")
	for _, k := range []string{"cli_ini_dir", "fpm_ini_dir"} {
		i.item(k, "99-observability-"+project+".ini", "Увімкнення PHP-розширень; лише після Composer")
	}
	i.services()
	i.sharedFiles()
	direct, installed := i.composer()
	backups := i.backups()
	return object{"read_only": true, "project": project, "settings_file": settings, "settings_found": saved != nil, "configuration": values, "project_items": i.items, "shared_files_to_review": i.edits, "shared_binaries": i.shared, "application_runtime_to_review": i.application, "composer_direct_requirements": direct, "installed_modules": installed, "backup_directories": backups, "keep_until_reviewed": []string{"opentelemetry/protobuf/excimer .so та інші ini", "системний користувач агентів та користувач MySQL", "бізнес-дані Magento, його журнали й основні служби", "центральні сховища, доступи й Grafana інших проєктів"}, "manual": "project-uninstallation.md", "warnings": i.warnings, "shell_variables": i.variables()}, nil
}

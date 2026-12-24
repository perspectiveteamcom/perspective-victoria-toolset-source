package wizard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/nginx"
	"victoria/observability-agent/internal/provision"
	"victoria/observability-agent/internal/rabbitmq"
)

func (w *Wizard) base() error {
	c := w.Config
	if c["features"] != "" {
		w.say("Функції комплекту: " + strings.ReplaceAll(c["features"], ",", ", "))
	}
	w.say("Усі шляхи належать цьому серверу. Enter залишає запропоноване значення.")
	w.field("magento_root", "Каталог Magento (із bin/magento)", "")
	owner := ""
	if info, err := os.Stat(c["magento_root"]); err == nil {
		if u, e := user.LookupId(strconv.Itoa(int(info.Sys().(*syscall.Stat_t).Uid))); e == nil {
			owner = u.Username
		}
	}
	w.field("user", "Користувач Magento CLI, cron і Composer", owner)
	if _, err := user.Lookup(c["user"]); err != nil {
		return errors.New("спочатку оберіть наявного користувача магазину")
	}
	for _, f := range [][3]string{{"agent_root", "Каталог установлення агентів", ""}, {"state_root", "Каталог черг агентів", ""}, {"bin_dir", "Каталог бінарників агентів", ""}, {"log_root", "Каталог журналів Magento", filepath.Join(c["magento_root"], "var/log")}, {"agent_user", "Системний користувач агентів", "observability"}, {"node", "Ім’я цього вузла", ""}, {"hostname", "Домен магазину без https://", ""}} {
		w.field(f[0], f[1], f[2])
	}
	expected := c["php_version"]
	if expected == "" {
		expected = "8.3"
	}
	w.field("php_bin", "CLI PHP магазину", lookup("php"+expected, lookup("php", "/usr/bin/php"+expected)))
	if w.err != nil {
		return w.err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, c["php_bin"], "-r", `echo PHP_MAJOR_VERSION,".",PHP_MINOR_VERSION;`).Output()
	if err != nil {
		return errors.New("CLI PHP не знайдено")
	}
	version := strings.TrimSpace(string(data))
	module := c["server_module"]
	if module == "ObservabilityOtel" && !slices.Contains([]string{"8.1", "8.2", "8.3", "8.4", "8.5"}, version) || module == "ObservabilityCompat" && version != "7.4" && version != "8.0" {
		return fmt.Errorf("PHP %s не відповідає адаптеру комплекту %s", version, module)
	}
	if module == "ObservabilityCompat" {
		b, err := exec.CommandContext(ctx, c["php_bin"], "-m").Output()
		if err != nil || !slices.Contains(strings.Fields(string(b)), "curl") {
			return errors.New("адаптеру Compat потрібен ext-curl")
		}
	}
	c["php_version"] = version
	for _, f := range [][3]string{{"phpize", "phpize саме цього PHP", lookup("phpize"+version, "/usr/bin/phpize"+version)}, {"php_config", "php-config саме цього PHP", lookup("php-config"+version, "/usr/bin/php-config"+version)}, {"fpm_bin", "Бінарник PHP-FPM", "/usr/sbin/php-fpm" + version}, {"fpm_service", "Служба FPM у systemd", "php" + version + "-fpm.service"}, {"fpm_pool", "Чинний пул FPM магазину (обов’язково)", ""}, {"fpm_pool_dir", "Каталог конфігурацій пулів FPM", "/etc/php/" + version + "/fpm/pool.d"}, {"fpm_config", "Головний конфіг FPM (як у ExecStart служби)", "/etc/php/" + version + "/fpm/php-fpm.conf"}, {"cli_ini_dir", "Каталог додаткових ini для CLI", "/etc/php/" + version + "/cli/conf.d"}, {"fpm_ini_dir", "Каталог додаткових ini для FPM", "/etc/php/" + version + "/fpm/conf.d"}, {"consumers", "Systemd consumers магазину через пробіл; - якщо немає", "-"}, {"supervisor_config", "Файл Supervisor consumers; - якщо немає", "-"}} {
		w.field(f[0], f[1], f[2])
	}
	for _, k := range []string{"consumers", "supervisor_config"} {
		if c[k] == "-" {
			c[k] = ""
		}
	}
	if c["supervisor_config"] != "" {
		w.field("supervisor_groups", "Групи Supervisor цього магазину через пробіл", "")
	} else {
		c["supervisor_groups"] = ""
	}
	w.choice("cron", "Підключити php.env до cron цього магазину?", true)
	c["create_cron"] = "no"
	if c["cron"] == "yes" {
		w.choice("create_cron", "Якщо cron магазину відсутній, створити його через Magento cron:install?", true)
	}
	if err := w.configureCronMetrics(); err != nil {
		return err
	}
	w.choice("compile", "Виконати DI та static-content deployment після Composer?", true)
	w.field("locales", "Локалі static-content через пробіл", "en_US")
	return w.err
}

func (w *Wizard) Configure() error {
	c := w.Config
	if err := w.base(); err != nil {
		return err
	}
	if err := w.services(); err != nil {
		return err
	}
	c["agent_group"] = c["agent_user"]
	if err := provision.Validate(c); err != nil {
		return err
	}
	if err := w.save(w.settingsPath()); err != nil {
		return err
	}
	if err := w.ports(true); err != nil {
		return err
	}
	if nginx.Managed(c) {
		c["nginx_status_url"] = nginx.Endpoint(c)
		if err := w.save(w.settingsPath()); err != nil {
			return err
		}
		if err := nginx.Run([]string{"nginx-status-prepare", w.settingsPath(), filepath.Join(w.Work, "nginx-status-preview")}, w.output); err != nil {
			return err
		}
		w.say("Буде підключено Nginx status: " + c["nginx_status_url"] + "; застосування потребує nginx reload.")
	}
	if c["metric_rabbitmq"] == "yes" && c["rabbitmq_mode"] == "managed" {
		dir := filepath.Join(w.Work, "rabbitmq-preview")
		if err := rabbitmq.Run([]string{"rabbitmq-prepare", w.settingsPath(), dir}, w.output); err != nil {
			return err
		}
		var p struct{ Restart bool }
		if err := hostconfig.Read(filepath.Join(dir, "plan.json"), &p); err != nil {
			return err
		}
		if p.Restart && !w.yes("Дозволити зміни приватного listener, rabbitmq_prometheus та restart RabbitMQ у цьому проході?", false) {
			return errors.New("зміни RabbitMQ скасовано")
		}
	}
	w.say(fmt.Sprintf("Середовище %s; Magento %s; користувач %s", c["project"], c["magento_root"], c["user"]))
	w.say(fmt.Sprintf("Агенти %s; черги %s; PHP %s; пул %s", c["agent_root"], c["state_root"], c["php_bin"], c["fpm_pool"]))
	w.say("Підготовка встановить агентів і PHP-розширення, перевірить конфіг та перезапустить " + c["fpm_service"] + " до Composer.")
	if !w.yes("Зберегти ці параметри?", true) {
		return errors.New("підготовку скасовано")
	}
	if w.err != nil {
		return w.err
	}
	path := filepath.Join(w.State, "settings.json")
	if b, err := os.ReadFile(path); err == nil {
		if err = hostconfig.Write(filepath.Join(w.State, "settings.previous.json"), b, 0600); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	c["prepared"], c["finished"] = "no", "no"
	return w.save(path)
}

package wizard

import (
	"bytes"
	"path/filepath"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/magento"
)

func (w *Wizard) composer() error {
	c := w.Config
	if c["prepared"] != "yes" || c["php_runtime_ready"] != "yes" {
		w.say("Спочатку успішно виконайте підготовку сервера з перезапуском FPM. Composer поки не запускайте.")
		return nil
	}
	base := w.feature("profiles") || w.feature("rum") || c["cron_metrics"] == "yes"
	trace := w.feature("otel")
	if !base && !trace {
		w.say("Для обраних функцій додатковий Magento-пакет через Composer не потрібен.")
		w.say("Наступний крок: sudo " + hostconfig.Quote(filepath.Join(c["agent_root"], "observability-agent")) + " setup --finish")
		return nil
	}
	w.say("Встановіть пакети від користувача " + c["user"] + " у каталозі " + c["magento_root"] + ".")
	var repos, required []string
	if base {
		repos = append(repos, "observability")
	}
	if trace {
		repos = append(repos, "observability-otel")
		if c["server_module"] == "ObservabilityCompat" {
			repos = append(repos, "observability-compat")
			required = append(required, "perspective/module-observability-otel:^1.0")
		} else {
			var b bytes.Buffer
			if err := magento.Run([]string{"otel-package-requirement", filepath.Join(c["agent_root"], "otel-fork.json")}, &b); err != nil {
				return err
			}
			required = append(required, strings.TrimSpace(b.String()))
		}
	}
	if base {
		constraint := "^1.0"
		if c["cron_metrics"] == "yes" {
			constraint = "^1.2"
		}
		required = append(required, "perspective/module-observability:"+constraint)
	}
	for _, r := range repos {
		w.say("  composer config repositories.perspective-" + r + " git https://github.com/perspectiveteamcom/magento2-" + r + ".git")
	}
	for i, v := range required {
		required[i] = hostconfig.Quote(v)
	}
	php := hostconfig.Quote(c["php_bin"])
	if w.fork() {
		php = hostconfig.Quote(filepath.Join(c["agent_root"], "php-runtime/otel/launchers/run-cli")) + " " + php
	}
	w.say("  " + php + " /path/to/composer.phar require " + strings.Join(required, " ") + " --with-dependencies")
	w.say("Збережіть composer.json і composer.lock у репозиторії магазину.")
	if base {
		w.say("Для встановленого Magento оберіть завершення зі збіркою або ввімкніть Perspective_Observability у штатному deployment магазину.")
	}
	if w.feature("rum") {
		w.say("Якщо розгортаєте Magento окремо, увімкніть Frontend RUM: bin/magento config:set observability/browser/enabled 1")
	}
	w.say("Після Composer: sudo " + hostconfig.Quote(filepath.Join(c["agent_root"], "observability-agent")) + " setup --finish")
	return w.err
}

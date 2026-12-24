package wizard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/inventory"
	"victoria/observability-agent/internal/journal"
	"victoria/observability-agent/internal/phpstage"
)

func lockState(state string, recovery bool) (func(), error) {
	f, err := os.OpenFile("/run/observability-setup.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("інший майстер уже змінює цей сервер")
	}
	if !recovery {
		if err = journal.Guard(state); err != nil {
			f.Close()
			return nil, err
		}
	}
	return func() { f.Close() }, nil
}
func bootstrap(source string) (hostconfig.Settings, string, error) {
	initial, err := hostconfig.Initial(source)
	if err != nil {
		return nil, "", err
	}
	state := filepath.Join("/var/lib/observability-setup", initial["project"])
	path := filepath.Join(state, "settings.json")
	f, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return initial, state, nil
	}
	if err != nil {
		return nil, "", err
	}
	if !f.Mode().IsRegular() || f.Sys().(*syscall.Stat_t).Uid != 0 {
		return nil, "", errors.New("settings must be a root-owned regular file")
	}
	saved, err := hostconfig.Load(path)
	if err != nil {
		return nil, "", err
	}
	if saved["project"] != "" && saved["project"] != initial["project"] {
		return nil, "", errors.New("settings belong to another project")
	}
	return bundleSettings(initial, saved), state, nil
}

func bundleSettings(initial, saved hostconfig.Settings) hostconfig.Settings {
	features := func(settings hostconfig.Settings) map[string]bool {
		names := map[string]bool{}
		for _, name := range strings.Split(settings["features"], ",") {
			if name == "traces" {
				name = "otel"
			}
			if name != "" {
				names[name] = true
			}
		}
		return names
	}
	result := maps.Clone(initial)
	maps.Copy(result, saved)
	changed := !maps.Equal(features(initial), features(saved)) ||
		hostconfig.Provider(saved) != initial["tracing_provider"] ||
		saved["server_module"] != initial["server_module"] ||
		(initial["php_version"] != "" && initial["php_version"] != saved["php_version"]) ||
		(saved["trace_sample_rate"] != "" && initial["trace_sample_rate"] != saved["trace_sample_rate"])
	for _, key := range []string{"features", "tracing_provider", "server_module", "trace_sample_rate"} {
		result[key] = initial[key]
	}
	if initial["php_version"] != "" {
		result["php_version"] = initial["php_version"]
	}
	if changed {
		for _, key := range []string{"prepared", "finished", "php_runtime_ready"} {
			result[key] = "no"
		}
	}
	return result
}

const Usage = `usage: observability-agent setup [--prepare | --finish [--skip-magento] | --cron-metrics | --check | --inventory | --refresh-traces | --recovery-report | --recover]
       observability-agent setup --prepare-otel-fpm SETTINGS DIR
       observability-agent otel-runtime-prepare --help`

func Setup(args []string, in io.Reader, out, log io.Writer) error {
	action := ""
	if len(args) > 0 {
		action = args[0]
	}
	aliases := map[string]string{"--stage-otel": "otel-distro", "--stage-otel-sapi": "otel-sapi-stage", "--build-otel-extension": "otel-extension-build", "--stage-otel-launchers": "otel-launch-stage", "--prepare-otel-runtime": "otel-runtime-prepare"}
	if command := aliases[action]; command != "" {
		_, err := phpstage.Run(command, args[1:], out)
		return err
	}
	switch action {
	case "--help", "-h":
		fmt.Fprintln(out, Usage)
		return nil
	case "--finish":
		if len(args) > 2 || (len(args) == 2 && args[1] != "--skip-magento") {
			return errors.New(Usage)
		}
	case "--prepare-otel-fpm":
		if len(args) != 3 {
			return errors.New(Usage)
		}
	case "", "--prepare", "--cron-metrics", "--check", "--inventory", "--refresh-traces", "--recover", "--recovery-report":
		if len(args) > 1 {
			return errors.New(Usage)
		}
	default:
		return errors.New(Usage)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	source := filepath.Dir(exe)
	if action == "--prepare-otel-fpm" {
		return fpm.PrepareCandidate(args[1], args[2], out)
	}
	if action == "--inventory" {
		return inventory.Collect(source, "", "", out)
	}
	if os.Geteuid() != 0 && action != "--inventory" && action != "--prepare-otel-fpm" {
		return errors.New("run the native wizard through sudo")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	work, err := os.MkdirTemp("", "observability-setup-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	var initial hostconfig.Settings
	if action == "--recover" || action == "--recovery-report" {
		var d struct{ Project string }
		if err = hostconfig.Read(filepath.Join(source, "deployment.json"), &d); err != nil {
			return err
		}
		if !hostconfig.Slug.MatchString(d.Project) {
			return errors.New("invalid project slug")
		}
		initial = hostconfig.Settings{"project": d.Project}
	} else {
		initial, err = hostconfig.Initial(source)
		if err != nil {
			return err
		}
	}
	state := filepath.Join("/var/lib/observability-setup", initial["project"])
	if action == "--recovery-report" {
		return journal.Report(state, out)
	}
	w := New(source, state, work, initial, in, out, log)
	w.ctx = ctx
	if action != "--inventory" && action != "--recover" && action != "--prepare-otel-fpm" {
		w.Config, _, err = bootstrap(source)
		if err != nil {
			return err
		}
	}
	if action != "" {
		return w.dispatch(args)
	}
	menu := []string{"Підготувати сервер і PHP (до Composer)", "Показати крок Composer", "Завершити після Composer", "Стан служб і PHP", "Журнали агентів", "Відновити перервану операцію", "Інвентаризація для плану переходу (JSON)", "Метрики Magento cron і heartbeat (SQL) для встановленого агента"}
	actions := []string{"", "--prepare", "composer", "--finish", "--check", "logs", "--recover", "--inventory", "--cron-metrics"}
	for w.err == nil && ctx.Err() == nil {
		w.say("Проєкт " + w.Config["project"] + ": native setup")
		for i, title := range menu {
			w.say(fmt.Sprintf("  %d. %s", i+1, title))
		}
		w.say("  0. Вихід")
		choice, e := strconv.Atoi(w.ask("Номер", "0", false))
		if errors.Is(w.err, io.EOF) {
			return nil
		}
		if w.err != nil {
			return w.err
		}
		if e != nil || choice < 0 || choice >= len(actions) {
			continue
		}
		if choice == 0 {
			return nil
		}
		if e = w.dispatch([]string{actions[choice]}); e != nil {
			fmt.Fprintln(log, e)
		}
		w.Config, _, err = bootstrap(source)
		if err != nil {
			return err
		}
	}
	return errors.Join(w.err, ctx.Err())
}
func (w *Wizard) dispatch(args []string) error {
	switch args[0] {
	case "--inventory":
		return inventory.Collect(w.Source, w.State, "", w.output)
	case "--prepare":
		return w.prepare()
	case "--finish":
		return w.finish(len(args) == 2)
	case "--cron-metrics":
		return w.updateCronMetrics()
	case "--refresh-traces":
		return w.refresh()
	case "--check":
		return w.status()
	case "--recover":
		return w.recover()
	case "logs":
		return w.run("journalctl", "--no-pager", "--since", "15 minutes ago", "-n", "100", "-u", "observability-"+w.Config["project"]+"-*")
	case "composer":
		return w.composer()
	}
	return errors.New(Usage)
}

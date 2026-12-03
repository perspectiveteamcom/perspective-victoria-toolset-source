// Package uninstall inventories an installation using filesystem reads only.
package uninstall

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

func Run(args []string, out io.Writer) (int, error) {
	f := flag.NewFlagSet("uninstall-plan", flag.ContinueOnError)
	slug := f.String("project", "", "project slug")
	settings := f.String("settings", "", "path to wizard settings.json")
	format := f.String("format", "text", "text or json")
	exe, err := os.Executable()
	if err != nil {
		return 1, err
	}
	source := f.String("bundle", filepath.Dir(exe), "agent bundle containing deployment.json")
	if err := f.Parse(args); err != nil {
		return 2, err
	}
	if f.NArg() != 0 || (*format != "text" && *format != "json") {
		return 2, errors.New("usage: uninstall-plan [--project SLUG] [--settings FILE] [--format text|json]")
	}
	if *slug == "" {
		path := *settings
		if path == "" {
			path = filepath.Join(*source, "deployment.json")
		}
		var warnings []string
		m, _ := read(path, &warnings).(object)
		*slug, _ = m["project"].(string)
	}
	if !regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`).MatchString(*slug) {
		return 2, errors.New("Вкажіть --project із коректним slug проєкту.")
	}
	if *settings == "" {
		*settings = filepath.Join("/var/lib/observability-setup", *slug, "settings.json")
	}
	r, err := inspect(*slug, *settings, *source)
	if err != nil {
		return 2, err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if *format == "json" {
		return 0, enc.Encode(r)
	}
	fmt.Fprintln(out, "ЛИШЕ ЗВІТ. Скрипт нічого не змінює і не виконує команди деінсталяції.")
	fmt.Fprintln(out, "Проєкт:", *slug, "\nІнструкція: project-uninstallation.md")
	for _, section := range [][2]string{
		{"shell_variables", "Змінні для команд інструкції (скопіюйте у термінал)"}, {"configuration", "Збережені параметри"}, {"project_items", "Проєктні файли та каталоги"},
		{"application_runtime_to_review", "PHP runtime магазину: спочатку відновити маршрути та процеси"}, {"shared_files_to_review", "Спільні файли для ручного редагування"},
		{"composer_direct_requirements", "Прямі Composer-залежності"}, {"installed_modules", "Установлені модулі"}, {"shared_binaries", "Спільні бінарники"},
		{"backup_directories", "Резервні копії"}, {"keep_until_reviewed", "Потребує окремої перевірки"}, {"warnings", "Зауваження"}} {
		fmt.Fprintln(out, "\n"+section[1]+":")
		if section[0] == "shell_variables" {
			for _, line := range r["shell_variables"].([]string) {
				fmt.Fprintln(out, line)
			}
		} else if err := enc.Encode(r[section[0]]); err != nil {
			return 1, err
		}
	}
	return 0, nil
}

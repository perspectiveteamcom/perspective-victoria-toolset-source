// Package manager implements the interactive central operator console.
package manager

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
)

type manager struct {
	root, state, slug, profile string
	fields                     map[string]string
	input                      *bufio.Scanner
	done, allowHTTP            bool
}

var slugRE = regexp.MustCompile("^[a-z][a-z0-9-]{1,47}$")

func Run(args []string) error {
	f := flag.NewFlagSet("observability", flag.ContinueOnError)
	slug := f.String("project", "", "open project settings")
	check := f.Bool("check", false, "check the central installation")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 0 || (*slug != "" && *check) {
		return errors.New("usage: observability [--project SLUG | --check]")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	m := manager{root: root, state: filepath.Join(root, ".local/manager"), input: bufio.NewScanner(os.Stdin)}
	if *check {
		return m.doctor()
	}
	if *slug != "" {
		if !slugRE.MatchString(*slug) {
			return errors.New("invalid project slug")
		}
		if err = m.load(m.profilePath(*slug)); err != nil {
			return err
		}
		m.projectMenu()
		return m.input.Err()
	}
	for !m.done {
		choice := m.menu("Observability: "+root, 3, "Центр: початкове налаштування та запуск", "Створити середовище проєкту", "Обрати наявне середовище", "Налаштувати HTTPS endpoint / конфіг Nginx", "Статус центральних служб", "Журнали служб", "Перевірити передумови", "Logs / Traces: встановити / оновити")
		switch choice {
		case 0:
			return m.input.Err()
		case 1:
			err = m.centralSetup()
		case 2:
			err = m.edit(true)
		case 3:
			err = m.selectProject()
		case 4:
			err = m.endpointSettings()
		case 5:
			err = m.status(false)
		case 6:
			err = m.status(true)
		case 7:
			err = m.doctor()
		case 8:
			err = m.viewers()
		}
		report(err)
	}
	return m.input.Err()
}
func report(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "Помилка:", err)
	}
}
func (m *manager) ask(label, defaultValue string) string {
	fmt.Print(label)
	if defaultValue != "" {
		fmt.Printf(" [%s]", defaultValue)
	}
	fmt.Print(": ")
	if !m.input.Scan() {
		m.done = true
		return ""
	}
	v := m.input.Text()
	if v == "" {
		return defaultValue
	}
	return v
}
func (m *manager) yes(label string, defaultYes bool) bool {
	d := "n"
	if defaultYes {
		d = "так"
	}
	switch strings.ToLower(m.ask(label+" (так/ні)", d)) {
	case "так", "т", "yes", "y":
		return true
	}
	return false
}
func (m *manager) menu(title string, def int, options ...string) int {
	fmt.Println("\n" + title)
	for i, s := range options {
		fmt.Printf("  %d. %s\n", i+1, s)
	}
	fmt.Println("  0. Назад / вихід")
	for !m.done {
		v := m.ask("Оберіть номер", strconv.Itoa(def))
		n, err := strconv.Atoi(v)
		if err == nil && n >= 0 && n <= len(options) {
			return n
		}
		if !m.done {
			fmt.Println("Введіть номер зі списку.")
		}
	}
	return 0
}
func (m *manager) projectMenu() {
	for !m.done {
		var err error
		fmt.Printf("\nFrontend RUM: %s · PHP CPU: %s\n", featureState(m.has("rum")), featureState(m.has("profiles")))
		switch m.menu("Середовище "+m.slug+" ("+m.profile+")", 1, "Редагувати параметри з поясненнями", "Перевірити YAML без генерації", "Підготувати бінарники, доступи й новий комплект", "Підключити останній комплект до Grafana", "Створити архів для сервера магазину", "Перевірити доступність endpoint", "Перевірити свіжі дані проєкту в центрі") {
		case 0:
			return
		case 1:
			err = m.edit(false)
		case 2:
			if err = m.load(m.profile); err == nil {
				err = m.render(m.profile, "", true)
			}
		case 3:
			err = m.generate()
		case 4:
			err = m.activate()
		case 5:
			err = m.export()
		case 6:
			if err = m.load(m.profile); err == nil {
				err = m.checkEndpoint(m.fields["endpoint"])
			}
		case 7:
			err = m.delivery()
		}
		report(err)
	}
}
func featureState(selected bool) string {
	if selected {
		return "вибрано"
	}
	return "вимкнено"
}
func exists(path string) bool { _, err := os.Stat(path); return err == nil }
func read(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSuffix(string(data), "\n")
}
func (m *manager) save(name, value string) error {
	if err := os.MkdirAll(m.state, 0700); err != nil {
		return err
	}
	return configfile.Write(filepath.Join(m.state, name), []byte(value+"\n"), 0600)
}
func run(cmd *exec.Cmd) error {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
func output(cmd *exec.Cmd) (string, error) {
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	return strings.TrimSpace(string(data)), err
}
func (m *manager) command(args ...string) *exec.Cmd {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = m.root
	return cmd
}

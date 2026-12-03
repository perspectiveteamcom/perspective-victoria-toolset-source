package rabbitmq

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
	"victoria/observability-agent/internal/listeners"
	"victoria/observability-agent/internal/metricsources"
)

type fileState = journal.FileState
type receipt struct {
	Format      int    `json:"format"`
	Project     string `json:"project"`
	Config      string `json:"config"`
	PluginsFile string `json:"plugins_file"`
	Block       string `json:"block"`
	Port        int    `json:"port"`
}
type change struct {
	Path    string     `json:"path"`
	Content string     `json:"content"`
	Before  *fileState `json:"before"`
	After   *fileState `json:"after"`
}
type plan struct {
	Format   int                   `json:"format"`
	Files    []change              `json:"files"`
	Sources  map[string]*fileState `json:"sources"`
	Includes map[string][]string   `json:"includes"`
	Before   *snapshot             `json:"before"`
	Restart  bool                  `json:"restart"`
	Receipt  receipt               `json:"receipt"`
}

func receiptPath(c settings) (string, error) {
	if !regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$").MatchString(c["project"]) {
		return "", errors.New("invalid RabbitMQ project")
	}
	return filepath.Join("/var/lib/observability-setup", c["project"], "rabbitmq.json"), nil
}
func confFiles(pattern string) ([]string, error) {
	names, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, n := range names {
		if !strings.HasPrefix(filepath.Base(n), ".") {
			out = append(out, n)
		}
	}
	return out, nil
}
func pluginText(old string, enabled bool) (string, error) {
	clean := strings.TrimSpace(regexp.MustCompile(`%[^\n]*`).ReplaceAllString(old, ""))
	if !regexp.MustCompile(`^\[\s*(?:[a-z][a-z0-9_]*(?:\s*,\s*[a-z][a-z0-9_]*)*)?\s*\]\s*\.$`).MatchString(clean) {
		return "", errors.New("unsupported enabled_plugins syntax")
	}
	names := regexp.MustCompile(`[a-z][a-z0-9_]*`).FindAllString(clean, -1)
	if slices.Contains(names, "rabbitmq_prometheus") != enabled {
		return "", errors.New("RabbitMQ enabled_plugins and running state differ")
	}
	if enabled {
		return old, nil
	}
	return "[" + strings.Join(append(names, "rabbitmq_prometheus"), ",") + "].\n", nil
}

func prepare(c settings, dir string) error {
	if !metricsources.RabbitManaged(c) {
		return errors.New("managed RabbitMQ is not selected")
	}
	if err := metricsources.Validate(c); err != nil {
		return err
	}
	current, err := inspect(c)
	if err != nil {
		return err
	}
	p := plan{Format: 1, Files: []change{}, Sources: map[string]*fileState{}, Includes: map[string][]string{}, Before: current}
	var modern []string
	original := map[string]string{}
	for _, name := range append(slices.Clone(current.Config), current.PluginsFile) {
		resolved, err := filepath.EvalSymlinks(name)
		if err != nil || name != resolved || !filepath.IsAbs(name) {
			return errors.New("RabbitMQ configuration must use regular files without symlinks: " + name)
		}
		s, err := journal.StateOf(name)
		if err != nil || s == nil || s.Mode&0022 != 0 {
			return errors.New("invalid RabbitMQ configuration type or permissions: " + name)
		}
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		original[name] = string(b)
		p.Sources[name] = s
	}
	for _, name := range current.Config {
		if filepath.Ext(name) == ".conf" {
			modern = append(modern, name)
			pattern := filepath.Join(filepath.Dir(name), "*.conf")
			p.Includes[pattern], err = confFiles(pattern)
			if err != nil {
				return err
			}
		}
	}
	chosen := c["rabbitmq_config"]
	if chosen == "" || chosen == "auto" {
		if len(modern) != 1 {
			return errors.New("choose an explicit active rabbitmq.conf when multiple configuration files are loaded")
		}
		chosen = modern[0]
	}
	if !slices.Contains(modern, chosen) {
		return errors.New("RabbitMQ configuration must be an active .conf file reported by the local broker")
	}
	path, err := receiptPath(c)
	if err != nil {
		return err
	}
	s, err := journal.StateOf(path)
	if err != nil {
		return err
	}
	p.Sources[path] = s
	var previous receipt
	if s != nil {
		if s.UID != 0 || s.Mode&0077 != 0 {
			return errors.New("invalid private RabbitMQ ownership receipt")
		}
		if err = hostconfig.Read(path, &previous); err != nil {
			return err
		}
		if previous.Format != 1 || previous.Project != c["project"] || previous.Config != chosen || previous.PluginsFile != current.PluginsFile {
			return errors.New("managed RabbitMQ configuration paths changed")
		}
	}
	old := original[chosen]
	if previous.Block != "" && strings.Count(old, previous.Block) != 1 {
		return errors.New("managed RabbitMQ block changed outside the wizard")
	}
	for _, name := range current.Config {
		content := original[name]
		if name == chosen && previous.Block != "" {
			content = strings.Replace(content, previous.Block, "", 1)
		}
		if regexp.MustCompile(`(?m)^\s*prometheus\.tcp\.`).MatchString(content) || strings.Contains(content, "rabbitmq_prometheus") {
			return errors.New("RabbitMQ already has Prometheus configuration outside this wizard")
		}
	}
	port, _ := strconv.Atoi(c["rabbitmq_port"])
	marker := "# observability " + c["project"] + " rabbitmq-prometheus"
	block := fmt.Sprintf("%s begin\nprometheus.tcp.ip = 127.0.0.1\nprometheus.tcp.port = %d\n%s end\n", marker, port, marker)
	updated := strings.TrimRight(old, " \r\t\n") + "\n\n" + block
	if previous.Block != "" {
		updated = strings.Replace(old, previous.Block, block, 1)
	}
	plugins, err := pluginText(original[current.PluginsFile], current.Enabled)
	if err != nil {
		return err
	}
	owners := listeners.Lookup(port)
	if len(owners) > 0 && (!current.Enabled || !owners.All(func(o listeners.Owner) bool { return o.PID == current.Identity[0] })) {
		return errors.New("RabbitMQ metrics port is occupied by another listener")
	}
	if len(owners) > 0 && !hasListener(current.Listeners, port, false) {
		return errors.New("chosen RabbitMQ port belongs to another broker protocol")
	}
	p.Receipt = receipt{1, c["project"], chosen, current.PluginsFile, block, port}
	for _, pair := range [][2]string{{chosen, updated}, {current.PluginsFile, plugins}} {
		name, content := pair[0], pair[1]
		if original[name] == content {
			continue
		}
		before := p.Sources[name]
		after := *before
		after.SHA = digest([]byte(content))
		p.Files = append(p.Files, change{name, content, before, &after})
	}
	p.Restart = len(p.Files) > 0
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err = hostconfig.JSON(filepath.Join(dir, "plan.json"), &p); err != nil {
		return err
	}
	if err = hostconfig.JSON(filepath.Join(dir, "receipt.json"), p.Receipt); err != nil {
		return err
	}
	if err = hostconfig.Write(filepath.Join(dir, "managed-files"), []byte(strings.Join([]string{chosen, current.PluginsFile, path, ""}, "\n")), 0600); err != nil {
		return err
	}
	for i, ch := range p.Files {
		dest := filepath.Join(dir, "file-"+strconv.Itoa(i))
		if err = copyState(ch.Path, dest, ch.Before); err != nil {
			return err
		}
		if err = os.WriteFile(dest, []byte(ch.Content), 0600); err != nil {
			return err
		}
		s, err := journal.StateOf(dest)
		if err != nil || !reflect.DeepEqual(s, ch.After) {
			return errors.New("RabbitMQ staged bytes or metadata differ from plan")
		}
	}
	return nil
}

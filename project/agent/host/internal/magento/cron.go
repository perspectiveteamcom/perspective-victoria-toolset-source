package magento

import (
	"path/filepath"
	"regexp"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
)

func matches(command, root string, depth int) bool {
	if depth > 64 {
		return false
	}
	words, err := hostconfig.Words(command)
	if err != nil {
		return false
	}
	target, err := hostconfig.Resolve(filepath.Join(root, "bin/magento"))
	if err != nil {
		return false
	}
	cwd := ""
	if len(words) > 2 && words[0] == "cd" && (words[2] == "&&" || words[2] == ";") && filepath.IsAbs(words[1]) {
		cwd, _ = hostconfig.Resolve(words[1])
	}
	for i, w := range words {
		if i+2 < len(words) && (filepath.Base(w) == "bash" || filepath.Base(w) == "sh") && (words[i+1] == "-c" || words[i+1] == "-lc") && matches(words[i+2], root, depth+1) {
			return true
		}
		if i+1 == len(words) || words[i+1] != "cron:run" {
			continue
		}
		path := w
		if !filepath.IsAbs(w) {
			if cwd == "" || (w != "bin/magento" && w != "./bin/magento") {
				continue
			}
			path = filepath.Join(cwd, w)
		}
		resolved, err := hostconfig.Resolve(path)
		if err == nil && resolved == target {
			return true
		}
	}
	return false
}

var schedule = regexp.MustCompile(`^(\s*@\w+\s+|(?:\s*\S+){5}\s+)(.+?)\n?$`)

func Cron(text string, c hostconfig.Settings, pause bool) (string, int) {
	var b strings.Builder
	count := 0
	wrapper := filepath.Join(c["agent_root"], "run-with-telemetry")
	for _, line := range strings.SplitAfter(text, "\n") {
		m := schedule.FindStringSubmatch(line)
		if s := strings.TrimSpace(line); s == "" || s[0] == '#' || m == nil || !matches(m[2], c["magento_root"], 0) {
			b.WriteString(line)
			continue
		}
		count++
		if pause {
			continue
		}
		command := m[2]
		if !strings.Contains(command, wrapper) {
			command = hostconfig.Quote(wrapper) + " /bin/sh -c " + hostconfig.Quote(command)
		}
		b.WriteString(m[1] + command + "\n")
	}
	return b.String(), count
}

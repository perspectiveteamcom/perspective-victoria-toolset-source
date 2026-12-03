package nginx

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

type generation struct {
	PIDFile string   `json:"pid_file"`
	Master  string   `json:"master"`
	Workers []string `json:"workers"`
}

func run(c hostconfig.Settings, timeout time.Duration, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c["nginx_bin"], args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}
func workers(master string) ([]string, error) {
	pid, err := strconv.Atoi(master)
	if err != nil || pid < 2 || strconv.Itoa(pid) != master {
		return nil, errors.New("invalid Nginx master PID")
	}
	children, err := os.ReadFile(filepath.Join("/proc", master, "task", master, "children"))
	if err != nil {
		return nil, err
	}
	result := []string{}
	for _, pid := range strings.Fields(string(children)) {
		cmd, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if bytes.HasPrefix(cmd, []byte("nginx: worker process")) {
			result = append(result, pid)
		}
	}
	return result, nil
}
func (g generation) live() (generation, error) {
	w, err := workers(g.Master)
	if err != nil {
		return g, err
	}
	data, err := os.ReadFile(g.PIDFile)
	if err != nil || strings.TrimSpace(string(data)) != g.Master {
		return g, errors.New("Nginx master changed")
	}
	cmd, err := os.ReadFile(filepath.Join("/proc", g.Master, "cmdline"))
	if err != nil || !bytes.HasPrefix(cmd, []byte("nginx: master process")) {
		return g, errors.New("cannot verify the Nginx master")
	}
	g.Workers = w
	return g, nil
}
func snapshot(c hostconfig.Settings, t *tree) (*generation, error) {
	var paths []string
	for _, n := range t.root.selectNodes("pid") {
		if len(n.args) == 1 {
			paths = append(paths, n.args[0].value)
		}
	}
	if len(paths) > 1 {
		return nil, errors.New("ambiguous Nginx pid configuration")
	}
	var path string
	if len(paths) == 1 {
		path = paths[0]
	} else {
		_, version, err := run(c, 10*time.Second, "-V")
		if err != nil {
			return nil, err
		}
		_, conf, _ := strings.Cut(version, "configure arguments:")
		m := regexp.MustCompile(`(?:^|\s)['"]?--pid-path=(?:'([^']+)'|"([^"]+)"|([^\s'"]+))`).FindStringSubmatch(conf)
		if m != nil {
			path = m[1] + m[2] + m[3]
		}
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("Nginx needs an absolute pid path for verified reload")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	g, err := (generation{PIDFile: path, Master: strings.TrimSpace(string(b))}).live()
	return &g, err
}
func (g generation) wait(drain bool) error {
	limit := 8 * time.Second
	if drain {
		limit = 30 * time.Second
	}
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		live, err := g.live()
		if err != nil {
			return err
		}
		old, newWorker := false, false
		for _, p := range live.Workers {
			if slices.Contains(g.Workers, p) {
				old = true
			} else {
				newWorker = true
			}
		}
		if drain && !old {
			return nil
		}
		if !drain && newWorker {
			time.Sleep(100 * time.Millisecond)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if drain {
		return errors.New("previous Nginx requests have not drained")
	}
	return errors.New("Nginx did not start a new worker generation after reload")
}

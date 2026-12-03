package tracediag

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var envKeys = strings.Fields("OTEL_PHP_AUTOLOAD_ENABLED OTEL_SDK_DISABLED PHP_INI_SCAN_DIR PHPRC")

func readObject(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if err = json.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	if value == nil {
		return nil, fmt.Errorf("invalid object in %s", path)
	}
	return value, nil
}
func selectKeys(value map[string]any, keys string) map[string]any {
	out := map[string]any{}
	for _, k := range strings.Fields(keys) {
		out[k] = value[k]
	}
	return out
}

func localSettings(project, state string) (map[string]any, int, error) {
	config, err := readObject(filepath.Join(state, project, "settings.json"))
	if err != nil {
		return nil, 0, err
	}
	root, ok := config["agent_root"].(string)
	if !ok || root == "" {
		return nil, 0, errors.New("missing agent_root")
	}
	envFiles := map[string]map[string]string{}
	result := map[string]any{"read_only": true, "project": project, "issues": []any{}, "environment_files": envFiles,
		"settings": selectKeys(config, "prepared finished runtime_applied tracing_provider fpm_mode fpm_pool trace_sample_rate")}
	for _, name := range []string{"php.env", "php-next.env"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		values := map[string]string{}
		for _, line := range strings.Split(string(data), "\n") {
			k, v, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
			if ok && slices.Contains(envKeys, k) {
				values[k] = v
			}
		}
		envFiles[name] = values
	}
	unit, _ := config["fpm_service"].(string)
	receipt, err := readObject(filepath.Join(root, "active-isolated-fpm.json"))
	if err == nil {
		result["active_receipt"] = selectKeys(receipt, "service config listeners")
		unit, _ = receipt["service"].(string)
		if !regexp.MustCompile("^observability-" + regexp.QuoteMeta(project) + `-php(?:-g[0-9a-f]{12})?\.service$`).MatchString(unit) {
			return nil, 0, errors.New("unexpected active service name")
		}
	} else if !os.IsNotExist(err) {
		return nil, 0, err
	}
	if unit == "" {
		return nil, 0, errors.New("missing fpm_service")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	service, err := exec.CommandContext(ctx, "systemctl", "show", "--property=ActiveState,SubState,MainPID", "--", unit).Output()
	if err != nil {
		return nil, 0, fmt.Errorf("systemctl show: %w", err)
	}
	lines := []string{}
	if len(service) > 0 {
		lines = strings.Split(strings.TrimRight(string(service), "\r\n"), "\n")
	}
	result["service"] = lines
	port := 8888
	if v, ok := config["metrics_port"]; ok {
		port, err = strconv.Atoi(fmt.Sprint(v))
		if err != nil || port < 1 || port > 65535 {
			return nil, 0, errors.New("invalid metrics port")
		}
	}
	return result, port, nil
}

func Run(args []string, out io.Writer) (int, error) {
	f := flag.NewFlagSet("trace-diagnostics", flag.ContinueOnError)
	project := f.String("project", "", "installed project slug")
	interval := f.Int("interval", 15, "sampling interval in seconds (1..60)")
	if err := f.Parse(args); err != nil {
		return 2, err
	}
	if f.NArg() != 0 || !regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,62}$").MatchString(*project) {
		return 2, errors.New("a valid --project is required")
	}
	if *interval < 1 || *interval > 60 {
		return 2, errors.New("interval must be 1..60 seconds")
	}
	result, port, err := localSettings(*project, "/var/lib/observability-setup")
	if err != nil {
		return 1, err
	}
	available := collect(result, port, time.Duration(*interval)*time.Second)
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		return 1, err
	}
	if !available {
		return 2, nil
	}
	return 0, nil
}

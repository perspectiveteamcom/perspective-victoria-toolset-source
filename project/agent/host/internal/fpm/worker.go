package fpm

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

var messagePrefix = regexp.MustCompile(`^.*?\b(?:NOTICE|WARNING|ERROR):\s*`)
var poolSection = regexp.MustCompile(`^\[([a-zA-Z0-9_.-]+)\]$`)

func Pools(text string, quotes bool) map[string]map[string]string {
	result := map[string]map[string]string{}
	var current map[string]string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(messagePrefix.ReplaceAllString(line, ""))
		m := poolSection.FindStringSubmatch(line)
		if m != nil {
			current = result[m[1]]
			if current == nil {
				current = map[string]string{}
				result[m[1]] = current
			}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if current != nil && ok {
			v = strings.TrimSpace(v)
			if !quotes {
				v = strings.Trim(v, "\"")
			}
			current[strings.TrimSpace(k)] = v
		}
	}
	return result
}
func poolCheck(c hostconfig.Settings, text string, telemetry bool, out io.Writer) error {
	pools := Pools(text, false)
	name := c["fpm_pool"]
	pool := pools[name]
	if pool["listen"] == "" || pool["listen"] == "undefined" {
		return errors.New("selected FPM pool has no active listener: " + name)
	}
	if telemetry {
		if pool["env[OTEL_SERVICE_NAME]"] != c["project"]+"-magento" {
			return errors.New("selected FPM pool lacks OTEL_SERVICE_NAME")
		}
		if c["metric_fpm"] == "yes" {
			if pool["pm.status_listen"] != c["fpm_status_address"] {
				return errors.New("selected FPM pool lacks the configured status listener")
			}
			for other, v := range pools {
				if other != name && v["pm.status_listen"] == c["fpm_status_address"] {
					return errors.New("FPM status listener assigned to another pool")
				}
			}
		}
	}
	fmt.Fprintf(out, "FPM pool: %s; listen: %s; user: %s\n", name, pool["listen"], pool["user"])
	return nil
}

const probePHP = `<?php header("Content-Type: application/json");
function observability_probe_NONCE() { return 1; }
$hook = false;
if (function_exists("OpenTelemetry\\Instrumentation\\hook")) {
    OpenTelemetry\Instrumentation\hook(null, "observability_probe_NONCE", function () use (&$hook) { $hook = true; });
    observability_probe_NONCE();
}
echo json_encode([
 "nonce"=>"NONCE","sapi"=>PHP_SAPI,"php"=>PHP_MAJOR_VERSION.".".PHP_MINOR_VERSION,
 "opentelemetry"=>phpversion("opentelemetry"),
 "excimer"=>phpversion("excimer"),"protobuf"=>extension_loaded("protobuf"),
 "curl"=>extension_loaded("curl"),
 "hook"=>$hook,
 "service"=>getenv("OTEL_SERVICE_NAME"),"autoload"=>getenv("OTEL_PHP_AUTOLOAD_ENABLED"),
 "sdk_disabled"=>getenv("OTEL_SDK_DISABLED"), "profiling_enabled"=>getenv("OBSERVABILITY_PROFILING_ENABLED")]);`

func loaded(value any) bool { return value != false && value != nil && value != "" }
func workerCheck(c hostconfig.Settings, text, mode string, out io.Writer) error {
	pool := Pools(text, false)[c["fpm_pool"]]
	listener := pool["listen"]
	if listener == "" || listener == "undefined" {
		return errors.New("no application FPM listener for selected pool")
	}
	if pool["chroot"] != "" && pool["chroot"] != "undefined" {
		return errors.New("FPM chroot needs a mapped private probe directory")
	}
	d, err := Probe(c, listener)
	if err != nil {
		return err
	}
	// The worker still serves the original PHP configuration until finish activates the private runtime.
	if mode == "before-activation" && c["server_module"] == "ObservabilityOtel" && c["runtime_applied"] != "yes" {
		fmt.Fprintf(out, "FPM pool %s responded on %s with PHP %s; private runtime activation follows Composer.\n", c["fpm_pool"], listener, d["php"])
		return nil
	}
	if err = verifyRuntime(c, d, mode); err != nil {
		return err
	}
	fmt.Fprintf(out, "FPM worker: %s; PHP %s; runtime verified\n", c["fpm_pool"], d["php"])
	return nil
}
func verifyRuntime(c hostconfig.Settings, d map[string]any, mode string) error {
	telemetry := mode == "telemetry"
	provider := c["tracing_provider"]
	module := c["server_module"]
	if provider == "" && module != "" {
		provider = "otel"
	}
	if module == "ObservabilityOtel" {
		version := regexp.MustCompile(`^1\.(\d+)\.\d+(?:[-+].*)?$`).FindStringSubmatch(fmt.Sprint(d["opentelemetry"]))
		if d["hook"] != true || version == nil {
			return errors.New("running FPM lacks the supported OpenTelemetry extension and hook")
		}
		minor, err := strconv.Atoi(version[1])
		if err != nil || minor < 4 {
			return errors.New("running FPM requires OpenTelemetry >=1.4 and <2.0")
		}
	} else if module == "ObservabilityCompat" {
		if !loaded(d["curl"]) || loaded(d["opentelemetry"]) || loaded(d["hook"]) {
			return errors.New("running FPM has conflicting or missing extensions for the Compat adapter")
		}
		if telemetry && d["autoload"] != nil && d["autoload"] != "" && d["autoload"] != "false" {
			return errors.New("Compat adapter requires OTEL_PHP_AUTOLOAD_ENABLED=false")
		}
	}
	// A native OpenTelemetry install checks the newly prepared Excimer
	// against the private PHP configuration before switching the live pool.
	if c.Has("profiles") && (telemetry || module != "ObservabilityOtel") {
		if !loaded(d["excimer"]) {
			return errors.New("running FPM has not loaded Excimer")
		}
		if telemetry && d["profiling_enabled"] != "true" {
			return errors.New("running FPM has not enabled CPU profiling for this pool")
		}
	}
	if telemetry && provider == "otel" {
		if d["service"] != c["project"]+"-magento" || d["sdk_disabled"] != "false" {
			return errors.New("running FPM telemetry environment does not match the selected project")
		}
		if module == "ObservabilityOtel" && d["autoload"] != "true" {
			return errors.New("running FPM has not enabled OpenTelemetry autoload")
		}
	}
	return nil
}

func Probe(c hostconfig.Settings, listener string) (map[string]any, error) {
	dir, err := os.MkdirTemp(c["agent_root"], ".fpm-probe-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = os.Chmod(dir, 0755); err != nil {
		return nil, err
	}
	b := make([]byte, 24)
	if _, err = rand.Read(b); err != nil {
		return nil, err
	}
	nonce := fmt.Sprintf("%x", b)
	path := filepath.Join(dir, "probe.php")
	if err = os.WriteFile(path, []byte(strings.ReplaceAll(probePHP, "NONCE", nonce)), 0600); err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0644); err != nil {
		return nil, err
	}
	var d map[string]any
	if err = fastCGI(listener, path, "/observability-runtime-probe.php", "", 5*time.Second, 65536, &d); err != nil {
		return nil, err
	}
	if d["nonce"] != nonce || d["sapi"] != "fpm-fcgi" {
		return nil, errors.New("FPM probe did not execute in requested worker")
	}
	if d["php"] != c["php_version"] {
		return nil, errors.New("running FPM uses a different PHP version from selected CLI")
	}
	delete(d, "nonce")
	return d, nil
}

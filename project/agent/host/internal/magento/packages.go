package magento

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
)

const base = "perspective/module-observability"
const otel = base + "-otel"
const compat = base + "-compat"
const auto = "open-telemetry/opentelemetry-auto-magento2"

type packageLock struct{ Name, Version, Reference string }
type contract struct {
	Name, Constraint, Reference string
	PDO                         packageLock `json:"standalone_pdo"`
}

var commit = regexp.MustCompile("^[a-f0-9]{40}$")

func readContract(path string) (contract, error) {
	var c contract
	if err := hostconfig.Read(path, &c); err != nil {
		return c, err
	}
	stable := regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	dev := regexp.MustCompile(`^dev-[A-Za-z0-9_./-]+#` + regexp.QuoteMeta(c.Reference) + "$")
	if c.Name != otel || !commit.MatchString(c.Reference) || (!stable.MatchString(c.Constraint) && !dev.MatchString(c.Constraint)) {
		return c, errors.New("invalid OpenTelemetry package contract")
	}
	return c, nil
}
func (c contract) checkPDO() error {
	if c.PDO.Name != "open-telemetry/opentelemetry-auto-pdo" || c.PDO.Version != "0.2.0" || !commit.MatchString(c.PDO.Reference) {
		return errors.New("invalid standalone OpenTelemetry PDO contract")
	}
	return nil
}

type composerPackage struct {
	Name, Type, Version string
	License             []string
	Require             map[string]string
	Autoload            struct {
		Files []string
		PSR   map[string]any `json:"psr-4"`
	}
}

func packages(path string) (map[string]composerPackage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var entries []json.RawMessage
	if strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
		var data struct{ Packages []json.RawMessage }
		err = json.Unmarshal(raw, &data)
		entries = data.Packages
	} else {
		err = json.Unmarshal(raw, &entries)
	}
	if err != nil {
		return nil, errors.New("invalid Composer installed package manifest")
	}
	result := map[string]composerPackage{}
	for _, row := range entries {
		var header struct{ Name string }
		if err = json.Unmarshal(row, &header); err != nil {
			return nil, err
		}
		p := composerPackage{Name: header.Name}
		if p.Name == otel {
			if err = json.Unmarshal(row, &p); err != nil {
				return nil, err
			}
		}
		result[p.Name] = p
	}
	return result, nil
}
func checkPackages(args []string) error {
	if len(args) < 2 || len(args) > 6 {
		return errors.New("provide Magento root, module and optional package contract, features, cron selection and runtime")
	}
	installed, err := packages(filepath.Join(args[0], "vendor/composer/installed.json"))
	if err != nil {
		return err
	}
	module := args[1]
	if module != "" && module != "ObservabilityOtel" && module != "ObservabilityCompat" {
		return errors.New("unsupported Magento module")
	}
	runtime := "extension"
	if len(args) > 5 {
		runtime = args[5]
	}
	if (runtime != "extension" && runtime != "distro") || (module == "ObservabilityCompat" && runtime != "extension") {
		return errors.New("unsupported PHP instrumentation runtime")
	}
	c := hostconfig.Settings{}
	if len(args) > 3 {
		c["features"] = args[3]
	}
	needed := []string{}
	cron := len(args) > 4 && args[4] == "yes"
	if c.Has("rum") || c.Has("profiles") || cron {
		needed = append(needed, base)
	}
	if module == "ObservabilityOtel" {
		needed = append(needed, otel)
	} else if module == "ObservabilityCompat" {
		needed = append(needed, compat)
	}
	for _, name := range needed {
		if _, ok := installed[name]; !ok {
			return errors.New("install Composer package first: " + name)
		}
	}
	if cron {
		if err := CheckCronModule(args[0]); err != nil {
			return err
		}
	}
	if module == "" {
		return nil
	}
	if _, ok := installed[auto]; ok {
		return errors.New("remove conflicting Magento instrumentation: " + auto)
	}
	if module == "ObservabilityCompat" {
		if p, ok := installed[otel]; ok && p.Type != "metapackage" {
			return errors.New("Compat adapter requires the Otel 1.x metapackage")
		}
		return nil
	}
	if _, ok := installed[compat]; ok {
		return errors.New("remove conflicting Magento instrumentation: " + compat)
	}
	if len(args) < 3 {
		return errors.New("OpenTelemetry fork contract required")
	}
	lock, err := readContract(args[2])
	if err != nil {
		return err
	}
	if err = lock.checkPDO(); err != nil {
		return err
	}
	p := installed[otel]
	_, has := installed[lock.PDO.Name]
	_, requires := p.Require[lock.PDO.Name]
	if runtime == "distro" && (has || requires) {
		return errors.New("PHP distro includes PDO instrumentation; remove Composer PDO package from candidate release")
	}
	if !slices.Contains(p.License, "MIT") || !slices.Contains(p.Autoload.Files, "_register.php") || p.Autoload.PSR["Mumzworld\\OpenTelemetry\\"] != "src/" {
		return errors.New("install the MIT-licensed Mumzworld-based OpenTelemetry fork before activation")
	}
	if !strings.HasPrefix(lock.Constraint, "dev-") && strings.TrimPrefix(p.Version, "v") != lock.Constraint {
		return fmt.Errorf("installed OpenTelemetry package version does not match bundle: %s", lock.Constraint)
	}
	return nil
}

// CheckCronModule checks for the base module's independent heartbeat and
// retention command, including installations without a tracing adapter.
func CheckCronModule(root string) error {
	for _, file := range []string{"Cron/Heartbeat.php", "Model/CronRetention.php", "Console/CronRetentionCommand.php", "etc/crontab.xml"} {
		st, err := os.Stat(filepath.Join(root, "vendor", base, file))
		if err != nil || !st.Mode().IsRegular() {
			return errors.New("Magento cron metrics require perspective/module-observability:^1.2 with heartbeat and cron retention support")
		}
	}
	return nil
}

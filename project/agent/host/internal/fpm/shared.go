package fpm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
)

var literalServiceArg = regexp.MustCompile(`^[A-Za-z0-9_./=+@:-]+$`)

func ApplicationPools(dump string) []string {
	var names []string
	for name, pool := range Pools(dump, false) {
		if name != "global" && pool["listen"] != "" && pool["listen"] != "undefined" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func SharedUnit(c hostconfig.Settings) string {
	return filepath.Join("/etc/systemd/system", c["fpm_service"]+".d", "observability-shared-php.conf")
}

func SharedModuleDir(c hostconfig.Settings) string {
	return filepath.Join("/usr/local/lib/observability/fpm", c["fpm_service"])
}

func serviceOverride(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = hostconfig.Quoted(arg)
	}
	return "# Managed by observability for all pools of this FPM service.\n[Service]\nExecStart=\nExecStart=" + strings.Join(quoted, " ") + "\n"
}

// Keep the service's original FPM configuration and append only module loading
// directives. Multiple projects can reuse the same service and module binaries.
func SharedStartup(c hostconfig.Settings, additions []string) (string, error) {
	start, err := property(c["fpm_service"], "ExecStart")
	if err != nil {
		return "", err
	}
	existing, err := os.ReadFile(SharedUnit(c))
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return sharedStartup(c, start, existing, additions)
}

func sharedStartup(c hostconfig.Settings, start string, existing []byte, additions []string) (string, error) {
	m := regexp.MustCompile(`argv\[\]=(.*?)\s*;\s*ignore_errors=`).FindStringSubmatchIndex(start)
	if m == nil {
		return "", errors.New("cannot read FPM ExecStart arguments")
	}
	args, err := hostconfig.Words(start[m[2]:m[3]])
	if err != nil || len(args) == 0 {
		return "", errors.New("invalid FPM ExecStart arguments")
	}
	// Only a default FPM command with literal paths is safe to reproduce in a drop-in.
	for _, arg := range args {
		if !literalServiceArg.MatchString(arg) {
			return "", errors.New("unsupported substitution or character in FPM ExecStart")
		}
	}
	root := SharedModuleDir(c)
	managed := regexp.MustCompile("^extension=" + regexp.QuoteMeta(root) + `/[a-f0-9]{64}/(opentelemetry|excimer)\.so$`)
	base := len(args)
	for base >= 2 && args[base-2] == "-d" && managed.MatchString(args[base-1]) {
		base -= 2
	}
	if (base != len(args) || existing != nil) && string(existing) != serviceOverride(args) {
		return "", errors.New("installed shared FPM drop-in differs from the active service")
	}
	if err := ServiceCheck(c, c["fpm_config"], start[:m[2]]+strings.Join(args[:base], " ")+start[m[3]:], false); err != nil {
		return "", err
	}
	for _, path := range additions {
		opt := "extension=" + path
		if !managed.MatchString(opt) {
			return "", fmt.Errorf("invalid shared PHP module: %s", path)
		}
		if !slices.Contains(args[base:], opt) {
			for _, old := range args[base:] {
				if strings.HasPrefix(old, "extension=") && filepath.Base(old) == filepath.Base(path) {
					return "", fmt.Errorf("the configured shared %s module failed its worker probe", filepath.Base(path))
				}
			}
			args = append(args, "-d", opt)
		}
	}
	if base == len(args) {
		return "", nil
	}
	return serviceOverride(args), nil
}

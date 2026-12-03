package phpstage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type phpBinaries struct{ CLI, FPM string }
type binary struct {
	Path string `json:"path"`
	SHA  string `json:"sha256"`
}

func identity(path string) (binary, error) {
	p, err := absolute(path)
	if err != nil {
		return binary{}, err
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		return binary{}, errors.New("PHP binary must be an executable file")
	}
	hash, err := digest(p)
	return binary{p, hash}, err
}
func invoke(dir string, env []string, timeout time.Duration, command string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = dir
	cmd.Env = env
	var out, diagnostics bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &diagnostics
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("%s: %w", filepath.Base(command), err)
	}
	return out.String(), diagnostics.String(), nil
}
func buildInfo(path string, env []string, api string) (map[string]string, error) {
	out, _, err := invoke("", env, 30*time.Second, path, "-n", "-i")
	if err != nil {
		return nil, err
	}
	info := map[string]string{}
	for _, key := range []string{"PHP Version", "PHP API", "Zend Extension Build", "Thread Safety", "Debug Build", "Server API"} {
		m := regexp.MustCompile("(?m)^" + regexp.QuoteMeta(key) + " => ([^\r\n]+)").FindStringSubmatch(out)
		if m == nil {
			return nil, fmt.Errorf("unable to identify PHP build: %s", key)
		}
		info[key], _, _ = strings.Cut(m[1], " => ")
	}
	if info["Server API"] != api {
		return nil, errors.New("select the PHP CLI and FPM binaries for the same installation")
	}
	delete(info, "Server API")
	return info, nil
}
func (p phpBinaries) inspect(env []string) (object, error) {
	cli, err := identity(p.CLI)
	if err != nil {
		return nil, err
	}
	fpm, err := identity(p.FPM)
	if err != nil {
		return nil, err
	}
	a, err := buildInfo(cli.Path, env, "Command Line Interface")
	if err != nil {
		return nil, err
	}
	b, err := buildInfo(fpm.Path, env, "FPM/FastCGI")
	if err != nil {
		return nil, err
	}
	if !same(a, b) {
		return nil, errors.New("PHP CLI and FPM have different builds")
	}
	return object{"php_build": a, "cli_binary": cli, "fpm_binary": fpm}, nil
}
func buildEnv() []string {
	return []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "PHP_INI_SCAN_DIR=", "OTEL_PHP_AUTOLOAD_ENABLED=false"}
}
func distroEnv() []string {
	return append(os.Environ(), "OTEL_PHP_ENABLED=false", "OTEL_PHP_AUTOLOAD_ENABLED=false")
}

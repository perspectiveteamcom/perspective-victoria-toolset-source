// run-with-telemetry loads the bundle environment and replaces itself with the application.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

var keyPattern = regexp.MustCompile("^[A-Z][A-Z0-9_]*$")

func run(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if name := filepath.Base(exe); name == "run-cli" || name == "run-fpm" {
		return private(exe, name, args)
	}
	envFile := filepath.Join(filepath.Dir(exe), "php.env")
	if len(args) >= 2 && args[0] == "--env-file" {
		envFile = args[1]
		args = args[2:]
	}
	if len(args) == 0 {
		return errors.New("usage: run-with-telemetry COMMAND [ARG ...]")
	}

	data, err := os.ReadFile(envFile)
	if err != nil {
		return err
	}
	configured := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || line[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !keyPattern.MatchString(k) || strings.ContainsRune(v, 0) {
			return errors.New("invalid environment file")
		}
		configured[k] = v
	}
	for k, v := range configured {
		if err = os.Setenv(k, v); err != nil {
			return err
		}
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, args, os.Environ())
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

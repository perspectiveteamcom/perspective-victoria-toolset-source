// Package setupupdate applies an installer update without touching running services.
package setupupdate

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"victoria/observability-agent/internal/journal"
)

var modes = map[string]os.FileMode{"README.md": 0644, "observability-agent": 0755, "run-with-telemetry": 0755, "rum-gateway": 0755, "profile-gateway": 0755}

func regular(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("expected a regular file: " + path)
	}
	return nil
}

func stageFiles(source, stage string) error {
	if err := regular(filepath.Join(source, "SHA256SUMS")); err != nil {
		return err
	}
	manifest, err := os.ReadFile(filepath.Join(source, "SHA256SUMS"))
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(string(manifest), "\n"), "\n") {
		sum, name, ok := strings.Cut(line, "  ")
		mode, known := modes[name]
		if !ok || !known || seen[name] {
			return errors.New("unexpected entry in SHA256SUMS")
		}
		seen[name] = true
		path := filepath.Join(source, name)
		if err := regular(path); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != sum {
			return errors.New("checksum mismatch: " + name)
		}
		if err = os.WriteFile(filepath.Join(stage, name), data, mode); err != nil {
			return err
		}
		if err = os.Chmod(filepath.Join(stage, name), mode); err != nil {
			return err
		}
	}
	if len(seen) != len(modes) {
		return errors.New("incomplete update manifest")
	}
	return nil
}

func Run(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: observability-agent install-setup-update /path/to/agent")
	}
	if os.Geteuid() != 0 {
		return errors.New("run through sudo")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return apply(ctx, filepath.Dir(exe), args[0], "/var/lib/observability-setup", "/run/observability-setup.lock", out)
}

func apply(ctx context.Context, source, target, state, lockPath string, out io.Writer) error {
	target, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	target, err = filepath.EvalSymlinks(target)
	if err != nil {
		return err
	}
	if source == target {
		return errors.New("select the existing installer directory")
	}
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("close the active installer: %w", err)
	}
	if err := regular(filepath.Join(target, "deployment.json")); err != nil {
		return err
	}
	if err := regular(filepath.Join(target, "observability-agent")); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		for _, name := range []string{"setup.sh", "setup-support.py"} {
			if err = regular(filepath.Join(target, name)); err != nil {
				return err
			}
		}
	}
	data, err := os.ReadFile(filepath.Join(target, "deployment.json"))
	if err != nil {
		return err
	}
	var deployment struct{ Project string }
	if err = json.Unmarshal(data, &deployment); err != nil {
		return err
	}
	if !regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$").MatchString(deployment.Project) {
		return errors.New("invalid project in deployment.json")
	}
	if err = journal.Guard(filepath.Join(state, deployment.Project)); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(target, ".setup-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = stageFiles(source, stage); err != nil {
		return err
	}
	return publish(ctx, target, stage, out)
}

package wizard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func (w *Wizard) command(program string, args ...string) *exec.Cmd {
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stdout = w.output
	cmd.Stderr = w.log
	return cmd
}
func (w *Wizard) run(program string, args ...string) error { return w.command(program, args...).Run() }
func (w *Wizard) capture(private bool, program string, args ...string) ([]byte, error) {
	cmd := w.command(program, args...)
	var b bytes.Buffer
	cmd.Stdout = &b
	if private {
		cmd.Stderr = &b
	}
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s failed: %w", filepath.Base(program), err)
	}
	return b.Bytes(), nil
}
func (w *Wizard) quiet(program string, args ...string) error {
	cmd := w.command(program, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}
func (w *Wizard) writeCmd(path string, private bool, program string, args ...string) error {
	b, err := w.capture(private, program, args...)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0600)
}
func (w *Wizard) packages(programs ...string) error {
	var missing []string
	for _, p := range programs {
		if _, err := exec.LookPath(p); err != nil {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	w.say("Потрібні системні інструменти: " + strings.Join(missing, " "))
	_, err := exec.LookPath("apt-get")
	apt := err == nil
	manager := "dnf"
	if apt {
		manager = "apt-get"
		if err = w.run(manager, "update"); err != nil {
			return err
		}
	}
	args := []string{"install", "-y"}
	seen := map[string]bool{}
	for _, p := range missing {
		pkg := filepath.Base(p)
		switch {
		case pkg == "setfacl" || pkg == "getfacl":
			pkg = "acl"
		case strings.HasPrefix(pkg, "phpize") || strings.HasPrefix(pkg, "php-config"):
			pkg = "php-devel"
			if apt {
				pkg = "php" + w.Config["php_version"] + "-dev"
			}
		case pkg == "crontab":
			pkg = "cronie"
			if apt {
				pkg = "cron"
			}
		case apt && (pkg == "gcc" || pkg == "make"):
			pkg = "build-essential"
		}
		if !seen[pkg] {
			args = append(args, pkg)
			seen[pkg] = true
		}
	}
	if err = w.run(manager, args...); err != nil {
		return err
	}
	for _, p := range missing {
		if _, err = exec.LookPath(p); err != nil {
			return errors.New("packages did not supply " + p)
		}
	}
	return nil
}
func (w *Wizard) acquire(recovery bool) (func(), error) {
	if err := os.MkdirAll(w.State, 0700); err != nil {
		return nil, err
	}
	return lockState(w.State, recovery)
}
func (w *Wizard) withRollback(action, undo func() error) (err error) {
	err = action()
	if err == nil {
		return nil
	}
	// An interrupted operation still needs a new context for service restoration.
	previous := w.ctx
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	w.ctx = ctx
	defer func() { cancel(); w.ctx = previous }()
	return errors.Join(err, undo())
}

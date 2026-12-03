package setupupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Keep original inodes (including ACLs, ownership and xattrs) until all renames succeed.
func publish(ctx context.Context, target, stage string, out io.Writer) error {
	type change struct {
		name   string
		exists bool
	}
	var changes []change
	for _, name := range []string{"rum-gateway", "profile-gateway", "run-with-telemetry", "observability-agent"} {
		// Older bundles placed their gateways beside the installer. Stage their
		// executable replacements for the next prepare, which switches systemd.
		if name == "rum-gateway" || name == "profile-gateway" {
			if _, err := os.Lstat(filepath.Join(target, name+".py")); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return err
			}
		}
		path := filepath.Join(target, name)
		err := regular(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		exists := err == nil
		if exists {
			a, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			b, err := os.ReadFile(filepath.Join(stage, name))
			if err != nil {
				return err
			}
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			if bytes.Equal(a, b) && info.Mode().Perm() == modes[name] {
				continue
			}
		}
		changes = append(changes, change{name, exists})
	}
	if len(changes) == 0 {
		fmt.Fprintln(out, "Installer is already current:", target)
		return nil
	}
	backup, err := os.MkdirTemp(target, ".setup-before-update-*")
	if err != nil {
		return err
	}
	for _, ch := range changes {
		if ch.exists {
			if err = os.Link(filepath.Join(target, ch.name), filepath.Join(backup, ch.name)); err != nil {
				return err
			}
		}
	}
	restore := func(applied []change, cause error) error {
		failures := []error{fmt.Errorf("%w; original files: %s", cause, backup)}
		for i := len(applied) - 1; i >= 0; i-- {
			ch := applied[i]
			dest := filepath.Join(target, ch.name)
			if !ch.exists {
				failures = append(failures, os.Remove(dest))
				continue
			}
			original := filepath.Join(backup, ch.name)
			tmp := filepath.Join(stage, "restore-"+ch.name)
			if err := os.Link(original, tmp); err != nil {
				failures = append(failures, err)
				continue
			}
			failures = append(failures, os.Rename(tmp, dest))
		}
		return errors.Join(failures...)
	}
	for i, ch := range changes {
		if err := ctx.Err(); err != nil {
			return restore(changes[:i], err)
		}
		if err = os.Rename(filepath.Join(stage, ch.name), filepath.Join(target, ch.name)); err != nil {
			return restore(changes[:i], err)
		}
	}
	if err := ctx.Err(); err != nil {
		return restore(changes, err)
	}
	fmt.Fprintln(out, "Updated installer:", target, "\nOriginal files:", backup)
	return nil
}

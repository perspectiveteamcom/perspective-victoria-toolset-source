package wizard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/native"
)

type ids struct{ uid, gid int }

func account(name string) (ids, string, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return ids{}, "", err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return ids{}, "", err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return ids{}, "", err
	}
	g, err := user.LookupGroupId(u.Gid)
	if err != nil {
		return ids{}, "", err
	}
	return ids{uid, gid}, g.Name, nil
}
func (w *Wizard) agentAccount() (ids, error) {
	c := w.Config
	owner, group, err := account(c["agent_user"])
	var unknown user.UnknownUserError
	if errors.As(err, &unknown) {
		if err = w.run("useradd", "--system", "--user-group", "--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", c["agent_user"]); err != nil {
			return owner, err
		}
		owner, group, err = account(c["agent_user"])
	}
	if err != nil {
		return owner, err
	}
	if owner.uid == 0 {
		return owner, errors.New("agent account must be unprivileged")
	}
	c["agent_group"] = group
	return owner, w.save(w.settingsPath())
}
func directory(path string, mode os.FileMode, owner ids) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() {
		return fmt.Errorf("expected directory: %s", path)
	}
	if err = os.Chown(path, owner.uid, owner.gid); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}
func bundleMode(rel string) uint32 {
	switch {
	case rel == "rum-gateway" || rel == "profile-gateway" || rel == "observability-agent" || rel == "run-with-telemetry" || rel == "setup.sh" || rel == "install-native.sh" || strings.HasPrefix(rel, "gateways/") || (strings.HasPrefix(rel, "release-marker/linux-") && filepath.Base(rel) == "release-marker"):
		return 0755
	case strings.HasPrefix(rel, "bin/") && rel != "bin/manifest.json" && rel != "bin/SHA256SUMS":
		return 0755
	case rel == "php.env" || rel == "php-fpm.conf" || rel == "php-extensions.ini" || rel == "setup-support.py":
		return 0644
	}
	return 0640
}
func (w *Wizard) publishBundle(t *transaction, stage string, owner ids) error {
	c := w.Config
	root := c["agent_root"]
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(entries) > 0 {
		var d struct{ Project string }
		if err = hostconfig.Read(filepath.Join(root, "deployment.json"), &d); err != nil || d.Project != c["project"] {
			return errors.New("agent directory already contains unrelated files")
		}
	}
	if present(root) {
		if err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && !d.Type().IsRegular() {
				return fmt.Errorf("unexpected link or special file in agent directory: %s", p)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if err = os.MkdirAll(c["bin_dir"], 0755); err != nil {
		return err
	}
	err = filepath.WalkDir(stage, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(stage, p)
		if err != nil {
			return err
		}
		dest := filepath.Join(root, rel)
		if d.IsDir() {
			if !present(dest) {
				t.createdDirs = append(t.createdDirs, dest)
			}
			return directory(dest, 0755, ids{0, owner.gid})
		}
		if !d.Type().IsRegular() {
			return errors.New("unexpected file in staged bundle: " + p)
		}
		return t.install(p, dest, bundleMode(rel), 0, owner.gid)
	})
	if err != nil {
		return err
	}
	if c["cron_metrics"] == "no" {
		if err := t.remove(filepath.Join(root, "cron-db-password")); err != nil {
			return err
		}
	}
	bin := filepath.Join(root, "bin")
	files, err := native.VerifiedBinaries(bin, w.output)
	if err != nil {
		return err
	}
	if len(files) > 0 {
		var records []struct{ Architecture string }
		if err = hostconfig.Read(filepath.Join(bin, "manifest.json"), &records); err != nil {
			return err
		}
		for _, r := range records {
			if r.Architecture != "" && r.Architecture != runtime.GOARCH {
				return errors.New("bundle binary architecture differs from this host")
			}
		}
	}
	for _, name := range files {
		if name == "node_exporter" && (c["metric_node"] != "yes" || c["node_mode"] == "existing") {
			continue
		}
		if err = t.install(filepath.Join(bin, name), filepath.Join(c["bin_dir"], name), 0755, 0, 0); err != nil {
			return err
		}
	}
	for _, name := range []string{"otelcol-contrib", "vmagent-prod"} {
		if _, err = exec.LookPath(filepath.Join(c["bin_dir"], name)); err != nil {
			return err
		}
	}
	for _, dir := range []string{"", "collector", "metrics", "profiles"} {
		if err = directory(filepath.Join(c["state_root"], dir), 0750, owner); err != nil {
			return err
		}
	}
	return nil
}

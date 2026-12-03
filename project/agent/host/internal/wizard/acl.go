package wizard

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type access struct {
	w      *Wizard
	backup string
	seen   map[string]bool
}

func (a *access) remember(path string, recursive bool) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if !recursive && a.seen[real] {
		return nil
	}
	args := []string{"-p", real}
	if recursive {
		args = append([]string{"-R"}, args...)
	}
	file, err := os.OpenFile(a.backup, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	cmd := a.w.command("getfacl", args...)
	cmd.Stdout = file
	if err = errors.Join(cmd.Run(), file.Sync(), file.Close()); err != nil {
		return err
	}
	if recursive {
		return filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error { a.seen[p] = true; return err })
	}
	a.seen[real] = true
	return nil
}
func (a *access) parents(path, account string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	for _, start := range []string{path, real} {
		for p := filepath.Dir(start); p != "/"; p = filepath.Dir(p) {
			if a.w.quiet("runuser", "-u", account, "--", "test", "-x", p) == nil {
				continue
			}
			if err = a.remember(p, false); err != nil {
				return err
			}
			if err = a.w.run("setfacl", "-m", "u:"+account+":--x", p); err != nil {
				return err
			}
		}
	}
	return nil
}
func (w *Wizard) configureAccess(t *transaction) error {
	c := w.Config
	a := access{w, filepath.Join(t.dir, "log-acl.txt"), map[string]bool{}}
	logs := []string{c["log_root"]}
	if rel, err := filepath.Rel(c["magento_root"], c["log_root"]); err == nil && filepath.IsLocal(rel) && c["release_candidate"] != "" {
		logs = append(logs, filepath.Join(c["release_candidate"], rel))
	}
	seen := map[string]bool{}
	for _, path := range logs {
		if !present(path) {
			u, _, err := account(c["user"])
			if err != nil {
				return err
			}
			if err = directory(path, 0750, u); err != nil {
				return err
			}
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		if err = a.parents(path, c["agent_user"]); err != nil {
			return err
		}
		if seen[real] {
			continue
		}
		seen[real] = true
		if err = a.remember(real, true); err != nil {
			return err
		}
		if err = w.run("setfacl", "-R", "-m", "u:"+c["agent_user"]+":r-X", real); err != nil {
			return err
		}
		if err = w.run("setfacl", "-m", "d:u:"+c["agent_user"]+":r-X", real); err != nil {
			return err
		}
	}
	for _, u := range []string{c["agent_user"], c["user"]} {
		for _, key := range strings.Fields("agent_root bin_dir") {
			if err := a.parents(c[key], u); err != nil {
				return err
			}
		}
	}
	return a.parents(c["state_root"], c["agent_user"])
}

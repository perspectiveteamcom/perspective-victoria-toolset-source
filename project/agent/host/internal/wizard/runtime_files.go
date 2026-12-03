package wizard

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"victoria/observability-agent/internal/journal"
)

// mkdir tracks only directories created by this transaction. Rollback leaves
// a directory in place if another process has added files to it.
func (t *transaction) mkdir(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := t.mkdir(filepath.Dir(path)); err != nil {
		return err
	}
	if err := os.Mkdir(path, 0755); err != nil {
		if os.IsExist(err) {
			return nil
		}
		return err
	}
	t.createdDirs = append(t.createdDirs, path)
	return nil
}

// The PHP builder publishes an entirely new tree or cleans up after itself.
// Record its files before changing any services so ordinary rollback can also
// remove the new runtime while checking for subsequent operator edits.
func (t *transaction) createdRuntime(root string) error {
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			t.createdDirs = append(t.createdDirs, path)
			return nil
		}
		s, err := journal.StateOf(path)
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("staged PHP runtime changed")
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			return err
		}
		t.entries[path] = &entry{Parent: parent, Versions: []*journal.FileState{s}}
		return nil
	})
	if err != nil {
		return err
	}
	return journal.Durable(filepath.Join(t.dir, "file-intents.json"), t.entries)
}

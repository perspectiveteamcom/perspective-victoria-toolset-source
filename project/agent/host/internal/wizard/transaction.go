package wizard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
)

type entry struct {
	Before   *journal.FileState   `json:"before"`
	Parent   string               `json:"parent"`
	Versions []*journal.FileState `json:"versions"`
}
type transaction struct {
	dir         string
	entries     map[string]*entry
	createdDirs []string
}

func newTransaction(state string) (*transaction, error) {
	parent := filepath.Join(state, "backups")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(parent, time.Now().UTC().Format("20060102T150405")+"-")
	if err != nil {
		return nil, err
	}
	return &transaction{dir: dir, entries: map[string]*entry{}}, nil
}
func present(path string) bool { _, err := os.Lstat(path); return err == nil }
func appendLine(path, text string) error {
	if strings.ContainsAny(text, "\r\n\x00") {
		return errors.New("invalid line in installer manifest")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, text)
	return errors.Join(err, f.Sync(), f.Close())
}
func (t *transaction) backup(dest string) (*entry, error) {
	if !filepath.IsAbs(dest) || filepath.Clean(dest) != dest {
		return nil, errors.New("expected absolute managed destination")
	}
	physical, err := hostconfig.Resolve(filepath.Dir(dest))
	if err != nil {
		return nil, err
	}
	if e := t.entries[dest]; e != nil {
		if e.Parent != physical {
			return nil, errors.New("managed parent directory changed: " + dest)
		}
		return e, nil
	}
	previous, err := journal.StateOf(dest)
	if err != nil {
		return nil, err
	}
	if previous != nil {
		copy := filepath.Join(t.dir, "files", dest)
		if err = os.MkdirAll(filepath.Dir(copy), 0700); err != nil {
			return nil, err
		}
		if err = journal.Publish(dest, copy, previous, true, func(*journal.FileState) error { return nil }); err != nil {
			return nil, err
		}
	} else {
		if err = hostconfig.Write(filepath.Join(t.dir, "missing", dest), nil, 0600); err != nil {
			return nil, err
		}
	}
	if err = appendLine(filepath.Join(t.dir, "files.list"), dest); err != nil {
		return nil, err
	}
	e := &entry{previous, physical, []*journal.FileState{}}
	t.entries[dest] = e
	return e, nil
}
func (t *transaction) intent(dest string, e *entry, state *journal.FileState) error {
	current, err := journal.StateOf(dest)
	if err != nil {
		return err
	}
	known := func(s *journal.FileState) bool { return reflect.DeepEqual(current, s) }
	if !known(e.Before) && !slices.ContainsFunc(e.Versions, known) {
		return errors.New("independent configuration edit preserved: " + dest)
	}
	if slices.ContainsFunc(e.Versions, func(s *journal.FileState) bool { return reflect.DeepEqual(s, state) }) {
		return nil
	}
	e.Versions = append(e.Versions, state)
	return journal.Durable(filepath.Join(t.dir, "file-intents.json"), t.entries)
}
func (t *transaction) install(src, dest string, mode uint32, uid, gid int) error {
	physical, err := hostconfig.Resolve(dest)
	if err != nil {
		return err
	}
	dest = physical
	s, err := journal.StateOf(src)
	if err != nil || s == nil {
		return errors.New("missing or unreadable installation source: " + src)
	}
	e, err := t.backup(dest)
	if err != nil {
		return err
	}
	if err = t.mkdir(filepath.Dir(dest)); err != nil {
		return err
	}
	after := &journal.FileState{SHA: s.SHA, Mode: mode, UID: uid, GID: gid}
	return journal.Publish(src, dest, after, false, func(actual *journal.FileState) error { return t.intent(dest, e, actual) })
}
func (t *transaction) remove(dest string) error {
	path, err := hostconfig.Resolve(dest)
	if err != nil {
		return err
	}
	if !present(path) {
		return nil
	}
	e, err := t.backup(path)
	if err != nil {
		return err
	}
	if err = t.intent(path, e, nil); err != nil {
		return err
	}
	return os.Remove(path)
}
func (t *transaction) restore() error {
	if err := journal.Restore(t.dir); err != nil {
		return err
	}
	for i := len(t.createdDirs) - 1; i >= 0; i-- {
		if err := os.Remove(t.createdDirs[i]); err != nil && !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
	}
	return nil
}

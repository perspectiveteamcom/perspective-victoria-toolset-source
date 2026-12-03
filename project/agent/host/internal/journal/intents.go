package journal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
)

type intent struct {
	Before   *FileState   `json:"before"`
	Parent   string       `json:"parent"`
	Versions []*FileState `json:"versions"`
}

func (i intent) permits(s *FileState) bool {
	return reflect.DeepEqual(s, i.Before) || slices.ContainsFunc(i.Versions, func(v *FileState) bool { return reflect.DeepEqual(s, v) })
}

type intents map[string]*intent

func checked(dir string) (intents, error) { return checkedExcept(dir, "") }
func checkedExcept(dir, except string) (intents, error) {
	path := filepath.Join(dir, "file-intents.json")
	entries := intents{}
	if err := read(path, &entries); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if entries == nil {
		return nil, errors.New("invalid file intents")
	}
	for dest, r := range entries {
		if err := checkEntry(dir, dest, r, dest == except); err != nil {
			return nil, err
		}
	}
	return entries, nil
}
func checkEntry(dir, dest string, r *intent, allowEdit bool) error {
	if !filepath.IsAbs(dest) || filepath.Clean(dest) != dest || r == nil {
		return errors.New("invalid managed destination")
	}
	parent, err := resolveParent(dest)
	if err != nil || parent != r.Parent {
		return fmt.Errorf("managed parent directory changed: %s", dest)
	}
	if r.Before != nil {
		s, err := StateOf(filepath.Join(dir, "files", dest))
		if err != nil || !reflect.DeepEqual(s, r.Before) {
			return errors.New("original backup changed: " + dest)
		}
	}
	live, err := StateOf(dest)
	if err != nil {
		return err
	}
	if !allowEdit && !r.permits(live) {
		return errors.New("Independent configuration edit preserved during rollback: " + dest)
	}
	return nil
}
func Check(dir string) error { _, err := checked(dir); return err }

// CheckExcept permits a separately verified settings edit. All backup hashes and parent paths are still checked.
func CheckExcept(dir, path string) error { _, err := checkedExcept(dir, path); return err }
func Install(dir, source, dest string, mode uint32) error {
	if !filepath.IsAbs(dest) || filepath.Clean(dest) != dest {
		return errors.New("invalid managed destination")
	}
	entries, err := checked(dir)
	if err != nil {
		return err
	}
	r := entries[dest]
	if r == nil {
		before, err := StateOf(filepath.Join(dir, "files", dest))
		if err != nil {
			return err
		}
		if before == nil && !exists(filepath.Join(dir, "missing", dest)) {
			return errors.New("missing original backup for " + dest)
		}
		live, err := StateOf(dest)
		if err != nil || !reflect.DeepEqual(live, before) {
			return errors.New("managed destination changed before installation: " + dest)
		}
		parent, err := resolveParent(dest)
		if err != nil {
			return err
		}
		r = &intent{before, parent, []*FileState{}}
		entries[dest] = r
	}
	sha, err := hash(source)
	if err != nil {
		return err
	}
	after := FileState{SHA: sha, Mode: mode, UID: os.Geteuid(), GID: os.Getegid()}
	if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	return Publish(source, dest, &after, false, func(actual *FileState) error {
		current, err := StateOf(dest)
		if err != nil {
			return err
		}
		if !r.permits(current) {
			return errors.New("destination changed during installation: " + dest)
		}
		if !slices.ContainsFunc(r.Versions, func(v *FileState) bool { return reflect.DeepEqual(v, actual) }) {
			r.Versions = append(r.Versions, actual)
		}
		if err = SyncTree(dir); err != nil {
			return err
		}
		return Durable(filepath.Join(dir, "file-intents.json"), entries)
	})
}
func Restore(dir string) error {
	entries, err := checked(dir)
	if err != nil {
		return err
	}
	for dest, r := range entries {
		if err = checkEntry(dir, dest, r, false); err != nil {
			return err
		}
		live, err := StateOf(dest)
		if err != nil {
			return err
		}
		if reflect.DeepEqual(live, r.Before) {
			continue
		}
		if r.Before == nil {
			if err = os.Remove(dest); err != nil {
				return err
			}
			if err = syncPath(filepath.Dir(dest)); err != nil {
				return err
			}
			continue
		}
		if err = Publish(filepath.Join(dir, "files", dest), dest, r.Before, true, func(*FileState) error { return checkEntry(dir, dest, r, false) }); err != nil {
			return err
		}
	}
	return nil
}

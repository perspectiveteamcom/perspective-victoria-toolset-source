package provision

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
)

func restore(before, target, published string) error {
	data, err := os.ReadFile(published)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	names := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	slices.Sort(names)
	names = slices.Compact(names)
	for _, name := range names {
		if name == "" {
			continue
		}
		first, _, _ := strings.Cut(name, "/")
		if !filepath.IsLocal(name) || filepath.Clean(name) != name || first == "php-runtime" {
			return errors.New("invalid agent rollback path")
		}
		src, dest := filepath.Join(before, name), filepath.Join(target, name)
		physical, err := hostconfig.Resolve(dest)
		if err != nil {
			return err
		}
		abs, err := filepath.Abs(dest)
		if err != nil || physical != abs {
			return errors.New("agent rollback path changed to symlink")
		}
		state, err := journal.StateOf(src)
		if err != nil {
			return err
		}
		if state == nil {
			info, e := os.Lstat(dest)
			if os.IsNotExist(e) {
				continue
			}
			if e != nil {
				return e
			}
			if info.Mode().IsRegular() {
				if err = os.Remove(dest); err != nil {
					return err
				}
			}
			continue
		}
		if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return err
		}
		if err = journal.Publish(src, dest, state, true, func(*journal.FileState) error { return nil }); err != nil {
			return err
		}
	}
	return nil
}

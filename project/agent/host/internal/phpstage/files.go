package phpstage

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type object = map[string]any

var simple = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)

func absolute(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}
func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func regular(path string) bool { st, err := os.Lstat(path); return err == nil && st.Mode().IsRegular() }
func realDir(path string) bool { st, err := os.Lstat(path); return err == nil && st.IsDir() }
func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}
func readJSON(path string, v any) error {
	if !regular(path) {
		return fmt.Errorf("expected regular file: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(data, '\n'), 0600)
}
func writeFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	return errors.Join(err, f.Close())
}
func destination(path string) (string, error) {
	if path == "" {
		return "", errors.New("destination required")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return "", errors.New("destination already exists or is inaccessible")
	}
	dir, err := absolute(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	dest := filepath.Join(dir, filepath.Base(path))
	if !simple.MatchString(dest) || strings.Contains("/"+path+"/", "/../") {
		return "", errors.New("destination must use simple path components")
	}
	return dest, nil
}

// Keep temporary content on the destination filesystem. RENAME_NOREPLACE also
// protects empty directories created between validation and publication.
func stageDir(dest string, mode os.FileMode, build func(string) error) error {
	temp, err := os.MkdirTemp(filepath.Dir(dest), ".otel-stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	staged := filepath.Join(temp, "staged")
	if err = os.Mkdir(staged, mode); err != nil {
		return err
	}
	if err = os.Chmod(staged, mode); err != nil {
		return err
	}
	if err = build(staged); err != nil {
		return err
	}
	return unix.Renameat2(unix.AT_FDCWD, staged, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE)
}
func modeOK(path string, dir bool, mode uint32, gid int) bool {
	st, err := os.Lstat(path)
	if err != nil || st.IsDir() != dir || !dir && !st.Mode().IsRegular() {
		return false
	}
	meta := st.Sys().(*syscall.Stat_t)
	return int(meta.Uid) == os.Geteuid() && meta.Mode&07777 == mode && (gid < 0 || int(meta.Gid) == gid)
}
func same(a, b any) bool {
	x, err := json.Marshal(a)
	y, err2 := json.Marshal(b)
	var left, right any
	return err == nil && err2 == nil && json.Unmarshal(x, &left) == nil &&
		json.Unmarshal(y, &right) == nil && reflect.DeepEqual(left, right)
}

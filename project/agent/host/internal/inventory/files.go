package inventory

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func readRegular(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit || !utf8.Valid(b) {
		return nil, errors.New("invalid or oversized input")
	}
	return b, nil
}
func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func statFields(path string, st os.FileInfo) (fields, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	s := st.Sys().(*syscall.Stat_t)
	return fields{"path": path, "resolved": resolved, "uid": s.Uid, "gid": s.Gid, "mode": fmt.Sprintf("0o%o", s.Mode&07777)}, nil
}
func pathRecord(path string) (fields, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	v, err := statFields(path, st)
	if err != nil {
		return nil, err
	}
	if st.Mode().IsRegular() {
		f, err := os.OpenFile(v["resolved"].(string), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		current, err := f.Stat()
		if err != nil || !os.SameFile(st, current) {
			return nil, errors.New("configuration file changed")
		}
		h := sha256.New()
		if _, err = io.Copy(h, f); err != nil {
			return nil, err
		}
		v["sha256"] = fmt.Sprintf("%x", h.Sum(nil))
	}
	return v, nil
}

var packageName = regexp.MustCompile(`^(?:(?:magento|open-telemetry|colinmollenhour|guzzlehttp|php-amqplib)/[a-z0-9_.-]+|perspective/module-observability(?:-otel|-compat)?|predis/predis)$`)
var packageVersion = regexp.MustCompile(`^[A-Za-z0-9.+_-]{1,100}$`)

func (r *report) packages() {
	p := fields{}
	r.values["composer"] = p
	root := r.c["magento_root"]
	if root == "" {
		return
	}
	for _, item := range [][2]string{{"locked", "composer.lock"}, {"installed", "vendor/composer/installed.json"}} {
		section := "composer_" + item[0]
		path := filepath.Join(root, item[1])
		resolved, err := filepath.EvalSymlinks(path)
		var b []byte
		if err == nil {
			b, err = readRegular(resolved, 128<<20)
		}
		if err != nil {
			r.result(section, nil, err)
			continue
		}
		var v any
		if json.Unmarshal(b, &v) != nil {
			r.issue(section, "InvalidJSON")
			continue
		}
		if obj, ok := v.(map[string]any); ok {
			v = obj["packages"]
			if v == nil {
				v = []any{}
			}
		}
		entries, ok := v.([]any)
		if !ok {
			r.issue(section, "UnsupportedFormat")
			continue
		}
		selected := map[string]string{}
		for _, raw := range entries {
			pkg, _ := raw.(map[string]any)
			n, _ := pkg["name"].(string)
			v, _ := pkg["version"].(string)
			if packageName.MatchString(n) && packageVersion.MatchString(v) {
				selected[n] = v
			}
		}
		p[item[0]] = fields{"versions": selected, "sha256": digest(b)}
	}
}
func (r *report) logFile(path string) (fields, error) {
	v := fields{"path": path, "exists": false, "readable_by_agent": nil}
	st, err := os.Stat(path)
	if os.IsNotExist(err) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	info, err := statFields(path, st)
	if err != nil {
		return nil, err
	}
	for k, x := range info {
		v[k] = x
	}
	s := st.Sys().(*syscall.Stat_t)
	regular := st.Mode().IsRegular()
	v["exists"], v["regular_file"], v["size_bytes"], v["mtime_ns"], v["inode"], v["device"] = true, regular, st.Size(), st.ModTime().UnixNano(), s.Ino, s.Dev
	if regular && r.c["agent_user"] != "" {
		ok, e := readable(path, r.c["agent_user"])
		v["readable_by_agent"] = r.result("log_access_"+filepath.Base(path), ok, e)
	}
	return v, nil
}
func readable(path, account string) (bool, error) {
	u, err := user.Lookup(account)
	if err != nil {
		return false, err
	}
	if u.Uid == strconv.Itoa(os.Geteuid()) {
		return unix.Faccessat(unix.AT_FDCWD, path, unix.R_OK, unix.AT_EACCESS) == nil, nil
	}
	if os.Geteuid() != 0 {
		return false, os.ErrPermission
	}
	_, err = command("runuser", "-u", account, "--", "test", "-r", path)
	if exitCode(err) == 1 {
		return false, nil
	}
	return err == nil, err
}
func (r *report) logs() {
	root := r.c["log_root"]
	if root == "" {
		return
	}
	rows := []any{}
	for _, name := range strings.Fields("system.log exception.log cron.log") {
		v, e := r.logFile(filepath.Join(root, name))
		rows = append(rows, r.result("log_metadata_"+name, v, e))
	}
	r.values["magento_log_files"] = fields{"configured_root": root, "agent_user": stringValue(r.c, "agent_user"), "collector_selection_verified": false, "files": rows}
}

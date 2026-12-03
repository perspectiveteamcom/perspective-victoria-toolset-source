package phpstage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"
)

func readConfig(path, root string) (string, []byte, error) {
	resolved, err := absolute(path)
	if err != nil {
		return "", nil, err
	}
	if !inside(root, resolved) {
		return "", nil, errors.New("PHP configuration resolves outside the selected configuration root")
	}
	f, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", nil, errors.New("PHP configuration must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, (8<<20)+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > 8<<20 {
		return "", nil, errors.New("PHP configuration exceeds staging limit")
	}
	return resolved, data, nil
}

var assignment = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_.]*)\s*=\s*(.*?)\s*$`)

func privateINI(data []byte) ([]byte, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("PHP configuration must use UTF-8")
	}
	var out strings.Builder
	for _, line := range strings.SplitAfter(string(data), "\n") {
		m := assignment.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
		if m != nil {
			key := strings.ToLower(m[1])
			value, _, _ := strings.Cut(m[2], ";")
			value = strings.Trim(strings.TrimSpace(value), "\"'")
			switch key {
			case "auto_prepend_file", "auto_append_file", "opcache.preload":
				if value != "" && !strings.EqualFold(value, "none") {
					return nil, errors.New("PHP preload or prepend/append requires a separate migration review")
				}
			case "extension", "zend_extension":
				if strings.ContainsAny(value, "$\\") {
					return nil, errors.New("dynamic PHP extension paths require a separate migration review")
				}
				name := strings.TrimSuffix(strings.ToLower(filepath.Base(value)), ".so")
				if name == "opentelemetry" || name == "opentelemetry_php_distro_loader" {
					continue
				}
			}
		}
		out.WriteString(line)
	}
	return []byte(out.String()), nil
}

type sapiSource struct{ name, main, scan string }
type iniSnapshot struct {
	selection object
	sources   []object
	contents  map[string][]byte
}

func (s sapiSource) collect(root, loader string) (iniSnapshot, error) {
	scan, err := absolute(s.scan)
	if err != nil {
		return iniSnapshot{}, err
	}
	if !inside(root, scan) || !realDir(scan) {
		return iniSnapshot{}, errors.New("PHP scan directory must be inside configuration root")
	}
	snap := iniSnapshot{object{"main": nil, "scan": scan}, []object{}, map[string][]byte{"php.ini": {}, "conf.d/9999-otel-distro.ini": []byte(loader)}}
	total := 0
	collect := func(key, path string) error {
		loc, data, err := readConfig(path, root)
		if err != nil {
			return err
		}
		total += len(data)
		if total > 16<<20 {
			return errors.New("PHP configuration exceeds SAPI staging limit")
		}
		snap.contents[key], err = privateINI(data)
		if err != nil {
			return err
		}
		snap.sources = append(snap.sources, object{"path": loc, "sha256": fmt.Sprintf("%x", sha256.Sum256(data))})
		if key == "php.ini" {
			snap.selection["main"] = loc
		}
		return nil
	}
	if s.main != "" {
		if err := collect("php.ini", s.main); err != nil {
			return iniSnapshot{}, err
		}
	}
	entries, err := os.ReadDir(scan)
	if err != nil {
		return iniSnapshot{}, err
	}
	index := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".ini") {
			continue
		}
		if index >= 256 || strings.IndexFunc(name, func(r rune) bool { return r > 127 }) >= 0 {
			return iniSnapshot{}, errors.New("invalid PHP configuration filename or too many entries")
		}
		if err := collect(fmt.Sprintf("conf.d/%04d-%s", index, name), filepath.Join(scan, name)); err != nil {
			return iniSnapshot{}, err
		}
		index++
	}
	return snap, nil
}

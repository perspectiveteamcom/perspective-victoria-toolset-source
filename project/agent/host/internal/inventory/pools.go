package inventory

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/hostconfig"
)

var include = regexp.MustCompile(`(?i)^\s*include\s*=\s*(.*?)\s*$`)

func inside(path, root string) bool {
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

type poolReader struct {
	root                          string
	forbidden                     []string
	visited, included, unresolved int
	remaining                     int64
	includes                      bool
}

func (p *poolReader) expand(path string, stack []string) (string, error) {
	if len(stack) > 16 || p.visited >= 257 {
		return "", errors.New("FPM includes exhausted")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if slices.Contains(stack, real) {
		return "", errors.New("recursive FPM include")
	}
	if len(stack) > 0 {
		st, err := os.Lstat(path)
		if err != nil || st.Mode()&os.ModeSymlink != 0 || !inside(real, p.root) || filepath.Ext(real) != ".conf" {
			return "", errors.New("unsafe FPM include")
		}
		for _, root := range p.forbidden {
			if inside(real, root) {
				return "", errors.New("FPM include in log directory")
			}
		}
	}
	p.visited++
	b, err := readRegular(real, p.remaining)
	if err != nil {
		return "", err
	}
	p.remaining -= int64(len(b))
	var out strings.Builder
	for _, line := range strings.SplitAfter(string(b), "\n") {
		m := include.FindStringSubmatch(line)
		if m == nil {
			out.WriteString(line)
			continue
		}
		p.includes = true
		pattern := m[1]
		if len(pattern) >= 2 && (pattern[0] == '"' || pattern[0] == '\'') && pattern[len(pattern)-1] == pattern[0] {
			pattern = pattern[1 : len(pattern)-1]
		}
		dir := filepath.Dir(pattern)
		parent, err := filepath.EvalSymlinks(dir)
		if err != nil || !filepath.IsAbs(pattern) || strings.ContainsAny(pattern, "$\\;#") || strings.ContainsAny(dir, "*?[") || !inside(parent, p.root) {
			p.unresolved++
			continue
		}
		paths, err := matches(dir, filepath.Base(pattern), 258-p.visited)
		if err != nil || len(paths) == 0 {
			p.unresolved++
			continue
		}
		for _, file := range paths {
			part, err := p.expand(file, append(stack, real))
			if err != nil {
				p.unresolved++
				continue
			}
			p.included++
			out.WriteString(part)
		}
		if p.visited >= 257 {
			p.unresolved++
		}
	}
	return out.String(), nil
}
func matches(dir, pattern string, limit int) ([]string, error) {
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{filepath.Join(dir, pattern)}, nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var paths []string
	for len(paths) < limit {
		names, err := f.Readdirnames(128)
		for _, n := range names {
			ok, e := filepath.Match(pattern, n)
			if e != nil {
				return nil, e
			}
			if ok {
				paths = append(paths, filepath.Join(dir, n))
				if len(paths) >= limit {
					break
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(paths)
	return paths, nil
}
func (r *report) pools() (fields, error) {
	c := r.c
	p := poolReader{remaining: 16 << 20}
	if c["fpm_pool_dir"] != "" {
		p.root, _ = hostconfig.Resolve(c["fpm_pool_dir"])
	}
	for _, path := range []string{c["log_root"], filepath.Join(c["magento_root"], "var/log")} {
		if filepath.IsAbs(path) {
			if root, err := hostconfig.Resolve(path); err == nil {
				p.forbidden = append(p.forbidden, root)
			}
		}
	}
	text, err := p.expand(c["fpm_config"], nil)
	if err != nil {
		return nil, err
	}
	r.values["fpm_config_inspection"] = fields{"main_file_only": p.included == 0, "includes_followed": p.included > 0, "includes_present": p.includes, "included_files": p.included, "unresolved_includes": p.unresolved, "syntax_validated": false, "runtime_verified": false}
	if p.unresolved > 0 {
		r.issue("fpm_config_includes", "NotInspected")
	}
	allowed := strings.Fields("user group listen listen.owner listen.group pm pm.max_children pm.status_path pm.status_listen clear_env chroot chdir php_admin_value[opcache.preload] php_admin_value[opcache.file_cache] php_admin_value[auto_prepend_file] php_admin_value[auto_append_file]")
	result := fields{}
	for pool, values := range fpm.Pools(text, false) {
		if pool == "global" {
			continue
		}
		v := fields{}
		for _, k := range allowed {
			if s, ok := values[k]; ok {
				v[k] = s
			}
		}
		result[pool] = v
	}
	if _, ok := result[c["fpm_pool"]]; !ok {
		return nil, errors.New("selected FPM pool absent")
	}
	return result, nil
}

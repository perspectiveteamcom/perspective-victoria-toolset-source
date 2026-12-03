package nginx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type tree struct {
	root           *scope
	files, aliases map[string]string
	includes       map[string][]string
}

var section = regexp.MustCompile(`(?m)^# configuration file (/[^\n]+):\n`)

func glob(pattern string) ([]string, error) {
	paths, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	resolved := []string{}
	for _, path := range paths {
		// Nginx/POSIX glob excludes leading periods unless explicitly requested.
		rparts := strings.Split(path, string(filepath.Separator))
		pat := strings.Split(pattern, string(filepath.Separator))
		hidden := false
		for i, seg := range rparts {
			if strings.HasPrefix(seg, ".") && i < len(pat) && !strings.HasPrefix(pat[i], ".") {
				hidden = true
				break
			}
		}
		if hidden {
			continue
		}
		dest, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, dest)
	}
	return resolved, nil
}
func effective(dump, main string) (*tree, error) {
	if len(dump) > 16<<20 {
		return nil, errors.New("Nginx dump exceeds the planning limit")
	}
	t := &tree{files: map[string]string{}, aliases: map[string]string{}, includes: map[string][]string{}}
	matches := section.FindAllStringSubmatchIndex(dump, -1)
	parsed := map[string]*scope{}
	for i, m := range matches {
		name := dump[m[2]:m[3]]
		end := len(dump)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		path, err := filepath.EvalSymlinks(name)
		if err != nil {
			return nil, err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		content := string(raw)
		if strings.TrimRight(dump[m[1]:end], "\n") != strings.TrimRight(content, "\n") {
			return nil, errors.New("Nginx source changed since nginx -T: " + name)
		}
		if previous, ok := t.files[path]; ok && previous != content {
			return nil, errors.New("conflicting Nginx source aliases")
		}
		t.files[path], t.aliases[filepath.Clean(name)] = content, path
		if parsed[path] == nil {
			parsed[path], err = parse(content, path)
			if err != nil {
				return nil, err
			}
		}
	}
	mainPath, err := filepath.EvalSymlinks(main)
	if err != nil {
		return nil, err
	}
	if parsed[mainPath] == nil {
		return nil, errors.New("Nginx -T omitted the selected main configuration")
	}
	type expansion struct {
		s     *scope
		depth int
	}
	cache := map[string]expansion{}
	var expand func(*scope, []string) (expansion, error)
	expand = func(s *scope, chain []string) (expansion, error) {
		res := expansion{s: &scope{}}
		for _, p := range s.parts {
			n := *p.node
			if n.name != "include" {
				if n.children != nil {
					x, err := expand(n.children, chain)
					if err != nil {
						return res, err
					}
					n.children = x.s
					res.depth = max(res.depth, x.depth)
				}
				res.s.parts = append(res.s.parts, part{node: &n})
				continue
			}
			if n.children != nil || len(n.args) != 1 {
				return res, errors.New("unsupported Nginx include directive")
			}
			pattern := n.args[0].value
			if strings.ContainsAny(pattern, "$\\") {
				return res, errors.New("dynamic Nginx include")
			}
			if !filepath.IsAbs(pattern) {
				pattern = filepath.Join(filepath.Dir(main), pattern)
			}
			names, err := glob(pattern)
			if err != nil {
				return res, err
			}
			t.includes[pattern] = names
			if len(names) == 0 && !strings.ContainsAny(pattern, "*?[") {
				return res, errors.New("included Nginx source is absent: " + pattern)
			}
			for _, name := range names {
				if parsed[name] == nil {
					return res, errors.New("Nginx includes changed since nginx -T")
				}
				if slices.Contains(chain, name) || len(chain) > 64 {
					return res, errors.New("recursive Nginx include")
				}
				x, ok := cache[name]
				if !ok {
					x, err = expand(parsed[name], append(slices.Clone(chain), name))
					if err != nil {
						return res, err
					}
					cache[name] = x
				}
				if len(chain)+1+x.depth > 65 {
					return res, errors.New("recursive Nginx include")
				}
				res.s.parts = append(res.s.parts, part{include: x.s})
				res.depth = max(res.depth, 1+x.depth)
			}
		}
		return res, nil
	}
	res, err := expand(parsed[mainPath], []string{mainPath})
	if err != nil {
		return nil, fmt.Errorf("plan Nginx includes: %w", err)
	}
	t.root = res.s
	if err = selectionBudget(t.root.occurrences(), false); err != nil {
		return nil, err
	}
	return t, nil
}

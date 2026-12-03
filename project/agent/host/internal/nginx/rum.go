package nginx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
)

func hasDirective(s *scope, directive, value string) bool {
	for _, n := range s.selectNodes(directive) {
		if n.has(value) {
			return true
		}
	}
	return false
}
func selectServer(s *scope, source, hostname string) (*node, error) {
	var matches, tls []*node
	for _, n := range s.selectNodes("server") {
		if n.children == nil || n.source != source || !hasDirective(n.children, "server_name", hostname) {
			continue
		}
		matches = append(matches, n)
		if hasDirective(n.children, "listen", "ssl") {
			tls = append(tls, n)
		}
	}
	if len(matches) > 1 && len(tls) == 1 {
		return tls[0], nil
	}
	if len(matches) != 1 {
		return nil, fmt.Errorf("select exactly one matching RUM server block; found %d", len(matches))
	}
	return matches[0], nil
}
func insert(text, kind, include, project, hostname, markerKind string) (string, error) {
	marker := "# observability " + project + " " + markerKind
	re := regexp.MustCompile("(?s)\n[ \t]*" + regexp.QuoteMeta(marker) + " begin\n.*?\n[ \t]*" + regexp.QuoteMeta(marker) + " end\n")
	text = re.ReplaceAllString(text, "")
	root, err := parse(text, "edit")
	if err != nil {
		return "", err
	}
	var candidates []*node
	var visit func(*scope)
	visit = func(s *scope) {
		for _, p := range s.parts {
			n := p.node
			if n.children != nil {
				if n.name == kind {
					candidates = append(candidates, n)
				}
				visit(n.children)
			}
		}
	}
	visit(root)
	if kind == "server" {
		all := &scope{}
		for _, n := range candidates {
			all.parts = append(all.parts, part{node: n})
		}
		server, err := selectServer(all, "edit", hostname)
		if err != nil {
			return "", err
		}
		candidates = []*node{server}
	}
	if len(candidates) != 1 {
		return "", fmt.Errorf("select a file with exactly one matching %s block", kind)
	}
	pos := candidates[0].closing
	return text[:pos] + "\n    " + marker + " begin\n    include " + include + ";\n    " + marker + " end\n" + text[pos:], nil
}

func identity(n *node) string {
	switch n.name {
	case "limit_req_zone":
		var zones []string
		for _, a := range n.args {
			if strings.HasPrefix(a.value, "zone=") {
				s, _, _ := strings.Cut(a.value[5:], ":")
				zones = append(zones, s)
			}
		}
		if len(zones) == 1 {
			return "zone:" + zones[0]
		}
	case "location":
		if len(n.args) > 0 && n.args[len(n.args)-1].value == "/__observability/rum" {
			return "location:/__observability/rum"
		}
	}
	return ""
}
func sameDirective(a, b *node) bool {
	if a.name != b.name || len(a.args) != len(b.args) || (a.children == nil) != (b.children == nil) {
		return false
	}
	for i := range a.args {
		if a.args[i].value != b.args[i].value {
			return false
		}
	}
	if a.children == nil {
		return true
	}
	// Compare expanded includes to generated directives, stopping at the first mismatch.
	expected := b.children.parts
	index := 0
	empty := map[*scope]bool{}
	var equal func(*scope) bool
	equal = func(s *scope) bool {
		if empty[s] {
			return true
		}
		start := index
		for _, p := range s.parts {
			if p.include != nil {
				if !equal(p.include) {
					return false
				}
				continue
			}
			if index >= len(expected) || !sameDirective(p.node, expected[index].node) {
				return false
			}
			index++
		}
		empty[s] = index == start
		return true
	}
	return equal(a.children) && index == len(expected)
}
func (t *tree) addRUM(c hostconfig.Settings, changed map[string]edit) error {
	if c["nginx"] != "yes" || !c.Has("rum") {
		return nil
	}
	http := t.root.selectNodes("http")
	if len(http) != 1 || http[0].children == nil {
		return errors.New("RUM needs exactly one Nginx http block")
	}
	for _, spec := range []struct{ kind, key, snippet string }{{"http", "nginx_main", "nginx-http.conf"}, {"server", "nginx_vhost", "nginx-rum.conf"}} {
		name, err := filepath.EvalSymlinks(c[spec.key])
		if err != nil {
			return err
		}
		before, ok := t.files[name]
		if !ok {
			return errors.New("selected RUM configuration absent from nginx -T: " + name)
		}
		file := filepath.Join(c["agent_root"], spec.snippet)
		st, err := os.Lstat(file)
		if err != nil || !st.Mode().IsRegular() {
			return errors.New("expected a regular generated RUM snippet: " + file)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		expected, err := parse(string(data), file)
		if err != nil {
			return err
		}
		if len(expected.parts) == 0 {
			return errors.New("empty generated RUM snippet")
		}
		scope := http[0].children
		if spec.kind == "server" {
			n, err := selectServer(scope, name, c["hostname"])
			if err != nil {
				return err
			}
			scope = n.children
		}
		present := 0
		for _, p := range expected.parts {
			wanted := p.node
			id := identity(wanted)
			if id == "" {
				return errors.New("unsupported generated RUM snippet: " + file)
			}
			matched := false
			for _, n := range scope.selectNodes(wanted.name) {
				if identity(n) == id {
					if matched || !sameDirective(n, wanted) {
						return errors.New("existing RUM directive differs from the generated snippet: " + wanted.name)
					}
					matched = true
				}
			}
			if matched {
				present++
			}
		}
		path, err := filepath.EvalSymlinks(file)
		if err != nil {
			return err
		}
		t.files[path] = string(data)
		if present == len(expected.parts) {
			continue
		}
		if present != 0 {
			return errors.New("partially installed RUM snippet")
		}
		e, ok := changed[name]
		if !ok {
			e.text = before
		}
		after, err := insert(e.text, spec.kind, file, c["project"], c["hostname"], spec.kind)
		if err != nil {
			return err
		}
		if after != e.text {
			changed[name] = edit{after, e.count + 1}
		}
	}
	return nil
}

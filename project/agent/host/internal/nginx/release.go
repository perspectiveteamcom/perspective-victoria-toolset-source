package nginx

import (
	"errors"
	"maps"
	"math/big"
	"path/filepath"
	"strings"
)

func under(path, root string) bool { return path == root || strings.HasPrefix(path, root+"/") }
func boundTo(value, prefix string) bool {
	return value == prefix || strings.HasPrefix(value, prefix+"/") || strings.HasPrefix(value, prefix+"$")
}

type roots []string

func (r roots) prefix(value string) string {
	for _, p := range r {
		if boundTo(value, p) {
			return p
		}
	}
	return ""
}

func (r routing) bindRelease(aliases, release map[string]string, edits map[location]string) error {
	if err := selectionBudget(r.all, true); err != nil {
		return err
	}
	roots := roots{release["link"], release["previous"], release["candidate"]}
	for _, p := range roots {
		if !filepath.IsAbs(p) || p == "/" || filepath.Clean(p) != p {
			return errors.New("invalid Magento release path")
		}
	}
	for name := range aliases {
		if under(name, roots[0]) {
			return errors.New("Nginx includes beneath the active Magento symlink need a stable external configuration")
		}
	}
	owned := map[*node]*big.Int{}
	for _, server := range r.servers {
		for n, count := range server.children.occurrences() {
			if owned[n] == nil {
				owned[n] = new(big.Int)
			}
			owned[n].Add(owned[n], count)
		}
	}
	for n, total := range r.all {
		exclusive := owned[n] != nil && owned[n].Cmp(total) == 0
		for i, arg := range n.args {
			if strings.Contains(arg.value, roots[0]) && !exclusive {
				return errors.New("active Magento release path is used outside the selected Nginx virtual host")
			}
			prefix := roots.prefix(arg.value)
			if owned[n] == nil || prefix == "" {
				continue
			}
			if !((i == 0 && (n.name == "root" || n.name == "alias")) || (i == 1 && (n.name == "set" || n.name == "fastcgi_param"))) {
				return errors.New("unsupported release-dependent Nginx directive: " + n.name)
			}
			if !exclusive {
				return errors.New("release path directive is shared with another Nginx context")
			}
			if under(n.source, roots[1]) || under(n.source, roots[2]) {
				return errors.New("do not edit Nginx configuration inside an immutable Magento release")
			}
			value := roots[2] + strings.TrimPrefix(arg.value, prefix)
			if value != arg.value {
				edits[n.position(i)] = value
			}
		}
	}
	for _, server := range r.servers {
		if err := roots.checkScope(server.children, map[string]bool{}, nil, ""); err != nil {
			return err
		}
	}
	return nil
}
func (r roots) checkScope(s *scope, inherited map[string]bool, scripts []string, root string) error {
	nodes := s.selectNodes("set", "root", "alias", "fastcgi_param", "fastcgi_pass", "{")
	bound := maps.Clone(inherited)
	delete(bound, "$document_root")
	delete(bound, "$realpath_root")
	isBound := func(value string) bool {
		if r.prefix(value) != "" {
			return true
		}
		for variable := range bound {
			if boundTo(value, variable) {
				return true
			}
		}
		return false
	}
	for _, n := range nodes {
		if n.name == "set" && len(n.args) == 2 {
			variable := n.args[0].value
			if isBound(n.args[1].value) {
				bound[variable] = true
			} else {
				delete(bound, variable)
			}
		}
	}
	var ownParams, hasPass bool
	var ownScripts []string
	for _, n := range nodes {
		switch n.name {
		case "root", "alias":
			if len(n.args) == 1 {
				root = n.args[0].value
			}
		case "fastcgi_pass":
			hasPass = true
		case "fastcgi_param":
			ownParams = true
			if len(n.args) >= 2 && n.args[0].value == "SCRIPT_FILENAME" {
				ownScripts = append(ownScripts, n.args[1].value)
			}
		}
	}
	if isBound(root) {
		bound["$document_root"] = true
		bound["$realpath_root"] = true
	}
	if ownParams {
		scripts = ownScripts
	}
	if hasPass {
		if len(scripts) == 0 {
			return errors.New("cannot bind SCRIPT_FILENAME to the selected candidate release")
		}
		for _, script := range scripts {
			if !isBound(script) {
				return errors.New("cannot bind every SCRIPT_FILENAME to the selected candidate release")
			}
		}
	}
	for _, n := range nodes {
		if n.children != nil {
			if n.name == "if" {
				for child := range n.children.occurrences() {
					if child.name == "set" {
						return errors.New("conditional Nginx path variables require an explicit release deployment integration")
					}
				}
			}
			if err := r.checkScope(n.children, bound, scripts, root); err != nil {
				return err
			}
		}
	}
	return nil
}

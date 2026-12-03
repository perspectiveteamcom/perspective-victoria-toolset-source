package nginx

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

type accessSummary struct {
	Directives  int               `json:"directives"`
	Disabled    int               `json:"disabled"`
	Conditional int               `json:"conditional"`
	Dynamic     int               `json:"dynamic_destinations"`
	Formats     []map[string]bool `json:"format_candidates"`
	Storefront  bool              `json:"storefront_scope_verified"`
	Provenance  bool              `json:"request_id_provenance_verified"`
	Logs        bool              `json:"log_contents_inspected"`
}

// Inventory only parses the supplied file. Running nginx -T can create logs and pid files.
func Inventory(source, text string) (map[string]any, bool, error) {
	tree, err := parse(text, source)
	if err != nil {
		return nil, false, err
	}
	access := accessSummary{Formats: []map[string]bool{}}
	rows := []map[string]any{}
	includes := false
	vars := map[string]*regexp.Regexp{}
	for _, name := range []string{"status", "request_id", "time_iso8601"} {
		vars[name] = regexp.MustCompile(`\$(?:\{` + name + `\}|` + name + `(?:[^A-Za-z0-9_]|$))`)
	}
	var walk func(*scope) error
	walk = func(s *scope) error {
		for _, part := range s.parts {
			n := part.node
			var values []string
			for _, t := range n.args {
				values = append(values, t.value)
			}
			switch n.name {
			case "include":
				includes = true
			case "proxy_pass", "listen", "server_name", "root", "fastcgi_pass":
				if n.name == "proxy_pass" {
					for i, v := range values {
						u, err := url.Parse(v)
						if err != nil {
							return err
						}
						host := u.Hostname()
						if host == "" {
							host = "unresolved"
						}
						if port := u.Port(); port != "" {
							host += ":" + port
						}
						values[i] = u.Scheme + "://" + host
					}
				}
				rows = append(rows, map[string]any{"source": source, "directive": n.name, "values": values})
			case "access_log":
				access.Directives++
				if len(values) > 0 {
					if values[0] == "off" {
						access.Disabled++
					}
					if strings.Contains(values[0], "$") {
						access.Dynamic++
					}
				}
				for _, v := range values {
					if strings.HasPrefix(v, "if=") {
						access.Conditional++
						break
					}
				}
			case "log_format":
				format := map[string]bool{"json_escape": false}
				content := ""
				if len(values) > 1 {
					content = strings.Join(values[1:], " ")
					for _, v := range values[1:] {
						if v == "escape=json" {
							format["json_escape"] = true
						}
					}
				}
				for k, r := range vars {
					format["references_"+k] = r.MatchString(content)
				}
				access.Formats = append(access.Formats, format)
			}
			if n.children != nil {
				if err := walk(n.children); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err = walk(tree); err != nil {
		return nil, false, err
	}
	return map[string]any{"directives": rows, "access_log_summary": access, "inspection": map[string]bool{"main_file_only": true, "includes_followed": false, "includes_present": includes, "syntax_validated": false, "runtime_verified": false}, "source_sha256": map[string]string{source: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}}, includes, nil
}

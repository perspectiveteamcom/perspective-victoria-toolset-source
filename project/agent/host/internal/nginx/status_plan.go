package nginx

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/listeners"
)

func validatePath(path string) error {
	if !regexp.MustCompile("^/[A-Za-z0-9_./-]+$").MatchString(path) || filepath.Clean(path) != path {
		return errors.New("select an absolute path without spaces or dot segments")
	}
	return nil
}
func ValidateStatus(c hostconfig.Settings) error {
	if !Managed(c) {
		return nil
	}
	port, err := strconv.Atoi(c["nginx_status_port"])
	if err != nil || port < 1024 || port > 65535 {
		return errors.New("invalid Nginx status port")
	}
	for _, key := range []string{"nginx_main", "nginx_bin", "nginx_status_file"} {
		if err := validatePath(c[key]); err != nil {
			return err
		}
	}
	path := c["nginx_status_file"]
	physical, err := hostconfig.Resolve(path)
	if err != nil || physical != path {
		return errors.New("Nginx status file must not use symlinks")
	}
	main, err := hostconfig.Resolve(c["nginx_main"])
	if err != nil {
		return err
	}
	if main == path || filepath.Ext(path) != ".conf" {
		return errors.New("choose a separate .conf file for Nginx status")
	}
	for _, key := range []string{"agent_root", "state_root"} {
		if c[key] != "" {
			base, err := hostconfig.Resolve(c[key])
			if err != nil {
				return err
			}
			if under(path, base) {
				return errors.New("keep Nginx status configuration outside agent and queue directories")
			}
		}
	}
	return nil
}
func prepareStatus(c hostconfig.Settings, dir string) error {
	if !Managed(c) {
		return errors.New("managed Nginx status is not selected")
	}
	if err := ValidateStatus(c); err != nil {
		return err
	}
	_, version, err := run(c, 10*time.Second, "-V")
	if err != nil || !strings.Contains(version, "--with-http_stub_status_module") {
		return errors.New("Nginx must include http_stub_status_module")
	}
	dump, _, err := run(c, 15*time.Second, "-T", "-c", c["nginx_main"])
	if err != nil {
		return errors.New("Nginx configuration check failed before status setup")
	}
	t, err := effective(dump, c["nginx_main"])
	if err != nil {
		return err
	}
	path, err := receiptPath(c)
	if err != nil {
		return err
	}
	receipt, err := saved(c, path)
	if err != nil {
		return err
	}
	if err = t.ownership(c, receipt); err != nil {
		return err
	}
	snippet := c["nginx_status_file"]
	for pattern := range t.includes {
		if strings.ContainsAny(pattern, "*?[") {
			// Also refuse wildcard directory ancestors that would implicitly load this file.
			matches, err := filepath.Match(strings.ReplaceAll(pattern, "/", "\x01"), strings.ReplaceAll(snippet, "/", "\x01"))
			if err != nil {
				return err
			}
			if matches {
				return errors.New("choose a Nginx status file outside existing wildcard includes")
			}
		}
	}
	port, _ := strconv.Atoi(c["nginx_status_port"])
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		if !errors.Is(err, syscall.EADDRINUSE) {
			return err
		}
		own, err := OwnListener(c, listeners.Lookup(port))
		if err != nil {
			return err
		}
		if !own {
			return errors.New("Nginx status port is occupied by an unowned listener")
		}
	} else {
		listener.Close()
	}
	p, r, err := t.statusPlan(c, path)
	if err != nil {
		return err
	}
	p.Runtime, err = snapshot(c, t)
	if err != nil {
		return err
	}
	if err = p.save(dir); err != nil {
		return err
	}
	if err = hostconfig.JSON(filepath.Join(dir, "receipt.json"), r); err != nil {
		return err
	}
	return hostconfig.Write(filepath.Join(dir, "managed-files"), []byte(strings.Join([]string{r.Path, r.Main, path, ""}, "\n")), 0600)
}
func (t *tree) statusPlan(c hostconfig.Settings, receiptPath string) (*plan, receipt, error) {
	http := t.root.selectNodes("http")
	if len(http) != 1 || http[0].children == nil {
		return nil, receipt{}, errors.New("managed Nginx status needs one http block")
	}
	extra := ""
	if len(http[0].children.selectNodes("auth_request")) > 0 {
		extra = "    auth_request off;\n"
	}
	port, _ := strconv.Atoi(c["nginx_status_port"])
	content := fmt.Sprintf("# Managed observability status for %s; instance-wide counters.\nserver {\n    listen 127.0.0.1:%d;\n    server_name \"\";\n    access_log off;\n    auth_basic off;\n%s    location = /stub_status {\n        allow 127.0.0.1;\n        deny all;\n        stub_status;\n    }\n    location / { return 404; }\n}\n", c["project"], port, extra)
	main, err := filepath.EvalSymlinks(c["nginx_main"])
	if err != nil {
		return nil, receipt{}, err
	}
	snippet := c["nginx_status_file"]
	changed, err := insert(t.files[main], "http", snippet, c["project"], c["hostname"], "http-status")
	if err != nil {
		return nil, receipt{}, err
	}
	p := t.plan(nil, "")
	for _, ch := range []struct{ name, text string }{{snippet, content}, {main, changed}} {
		if _, ok := p.Sources[ch.name]; !ok {
			p.Sources[ch.name] = nil
		}
		if t.files[ch.name] != ch.text {
			p.Files = append(p.Files, change{Path: ch.name, Before: p.Sources[ch.name], After: hash(ch.text), Content: ch.text})
		}
	}
	b, err := os.ReadFile(receiptPath)
	if err == nil {
		h := hash(string(b))
		p.Sources[receiptPath] = &h
	} else if os.IsNotExist(err) {
		p.Sources[receiptPath] = nil
	} else {
		return nil, receipt{}, err
	}
	p.Aliases[receiptPath] = receiptPath
	p.Aliases[snippet] = snippet
	return p, receipt{1, c["project"], main, snippet, port, hash(content)}, nil
}

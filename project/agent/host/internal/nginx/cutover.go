package nginx

import (
	"errors"
	"net/url"
	"path/filepath"
	"slices"
	"time"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/release"
)

func Cutover(c hostconfig.Settings, old, next, dir string) error {
	smoke, err := url.Parse(c["fpm_smoke_url"])
	if err != nil || smoke.Scheme != "http" || smoke.Hostname() != "127.0.0.1" || smoke.Port() == "" || smoke.User != nil || smoke.Fragment != "" || smoke.Path == "" {
		return errors.New("expected loopback shop HTTP smoke URL")
	}
	dump, _, err := run(c, 15*time.Second, "-T", "-c", c["nginx_main"])
	if err != nil {
		return errors.New("Nginx configuration check failed before cutover")
	}
	t, err := effective(dump, c["nginx_main"])
	if err != nil {
		return err
	}
	routing, err := t.routing(c["hostname"])
	if err != nil {
		return err
	}
	matched := false
	port := smoke.Port()
	for _, server := range routing.servers {
		fast := false
		for n := range server.children.occurrences() {
			if n.name == "fastcgi_pass" {
				fast = true
				break
			}
		}
		if !fast {
			continue
		}
		for _, n := range server.children.selectNodes("listen") {
			if len(n.args) > 0 && !n.has("ssl") && slices.Contains([]string{port, "127.0.0.1:" + port, "0.0.0.0:" + port, "*:" + port}, n.args[0].value) {
				matched = true
			}
		}
	}
	if !matched {
		return errors.New("loopback smoke must reach the selected shop's FastCGI server")
	}
	app, err := release.Preview(c)
	if err != nil {
		return err
	}
	var paths map[string]string
	if app != nil {
		paths = map[string]string{"link": app.Link, "candidate": app.Candidate, "previous": app.Previous}
	}
	plan, err := t.fastcgi(c, old, next, paths)
	if err != nil {
		return err
	}
	plan.Runtime, err = snapshot(c, t)
	if err != nil {
		return err
	}
	if err = plan.save(dir); err != nil {
		return err
	}
	if app != nil {
		return hostconfig.JSON(filepath.Join(dir, "release-plan.json"), app)
	}
	return nil
}

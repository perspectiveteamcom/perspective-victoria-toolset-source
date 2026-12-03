package nginx

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/listeners"
)

type receipt struct {
	Format  int    `json:"format"`
	Project string `json:"project"`
	Main    string `json:"main"`
	Path    string `json:"path"`
	Port    int    `json:"port"`
	SHA     string `json:"sha256"`
}

func Managed(c hostconfig.Settings) bool {
	return c["metric_nginx"] == "yes" && c["nginx_status_mode"] == "managed"
}
func Endpoint(c hostconfig.Settings) string {
	if Managed(c) {
		p, _ := strconv.Atoi(c["nginx_status_port"])
		return fmt.Sprintf("http://127.0.0.1:%d/stub_status", p)
	}
	return c["nginx_status_url"]
}
func receiptPath(c hostconfig.Settings) (string, error) {
	if !regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$").MatchString(c["project"]) {
		return "", errors.New("invalid Nginx status project")
	}
	return filepath.Join("/var/lib/observability-setup", c["project"], "nginx-status.json"), nil
}
func rootFile(path string, forbidden os.FileMode) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&forbidden != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
		return errors.New("invalid owner, type or permissions: " + path)
	}
	return nil
}
func saved(c hostconfig.Settings, target string) (*receipt, error) {
	if err := rootFile(target, 0077); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var r receipt
	if err := hostconfig.Read(target, &r); err != nil {
		return nil, err
	}
	main, err := filepath.EvalSymlinks(c["nginx_main"])
	if err != nil {
		return nil, err
	}
	if r.Format != 1 || r.Project != c["project"] || r.Main != main || r.Path != c["nginx_status_file"] {
		return nil, errors.New("managed Nginx status paths or receipt changed")
	}
	path, err := filepath.EvalSymlinks(r.Path)
	if err != nil || path != r.Path {
		return nil, errors.New("managed Nginx status file changed: " + r.Path)
	}
	if err = rootFile(path, 0022); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil || hash(string(b)) != r.SHA {
		return nil, errors.New("managed Nginx status file changed outside the wizard: " + path)
	}
	return &r, nil
}
func (t *tree) ownership(c hostconfig.Settings, r *receipt) error {
	path, err := filepath.EvalSymlinks(c["nginx_main"])
	if err != nil {
		return err
	}
	main := t.files[path]
	marker := "# observability " + c["project"] + " http-status"
	if r == nil {
		_, err := os.Lstat(c["nginx_status_file"])
		if !os.IsNotExist(err) || strings.Contains(main, marker) {
			return errors.New("Nginx status path/include already exists without an ownership receipt")
		}
		return nil
	}
	block := "\n    " + marker + " begin\n    include " + c["nginx_status_file"] + ";\n    " + marker + " end\n"
	if strings.Count(main, marker+" begin") != 1 || strings.Count(main, marker+" end") != 1 || !strings.Contains(main, block) {
		return errors.New("managed Nginx status include changed outside the wizard")
	}
	count := 0
	for _, h := range t.root.selectNodes("http") {
		for _, s := range h.children.selectNodes("server") {
			if s.source == r.Path {
				count++
			}
		}
	}
	if count != 1 {
		return errors.New("managed Nginx status server must be included exactly once in http")
	}
	return nil
}
func OwnListener(c hostconfig.Settings, owners listeners.Owners) (bool, error) {
	path, err := receiptPath(c)
	if err != nil {
		return false, err
	}
	r, err := saved(c, path)
	if err != nil || r == nil {
		return false, err
	}
	port, err := strconv.Atoi(c["nginx_status_port"])
	if err != nil || r.Port != port {
		return false, err
	}
	dump, _, err := run(c, 15*time.Second, "-T", "-c", c["nginx_main"])
	if err != nil {
		return false, err
	}
	t, err := effective(dump, c["nginx_main"])
	if err != nil {
		return false, err
	}
	if err = t.ownership(c, r); err != nil {
		return false, err
	}
	g, err := snapshot(c, t)
	if err != nil {
		return false, err
	}
	return owners.All(func(o listeners.Owner) bool { return o.PID == g.Master || slices.Contains(g.Workers, o.PID) }), nil
}

var StubStatus = regexp.MustCompile(`^\s*Active connections:\s*(\d+)\s+server accepts handled requests\s+(\d+)\s+(\d+)\s+(\d+)\s+Reading:\s*(\d+)\s+Writing:\s*(\d+)\s+Waiting:\s*(\d+)\s*$`)

func checkStatus(c hostconfig.Settings) error {
	u, err := url.Parse(Endpoint(c))
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil {
		return errors.New("managed Nginx status must be private HTTP")
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := http.Client{Timeout: 3 * time.Second, Transport: transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := client.Get(u.String())
	if err != nil {
		return err
	}
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || r.StatusCode != 200 || len(data) > 4096 || !StubStatus.Match(data) {
		return errors.New("managed Nginx status did not return valid stub_status data")
	}
	return nil
}

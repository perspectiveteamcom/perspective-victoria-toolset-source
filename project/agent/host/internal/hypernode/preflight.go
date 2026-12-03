package hypernode

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

type check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type preflightReport struct {
	OK      bool     `json:"ok"`
	Project string   `json:"project"`
	Root    string   `json:"agent_root"`
	Checks  []check  `json:"checks"`
	Sources []string `json:"sources,omitempty"`
}

// supervisorctl locates the Supervisor control binary. Hypernode ships it in
// the app PATH; tests override it via the SUPERVISORCTL environment variable.
func supervisorctl() string {
	if v := os.Getenv("SUPERVISORCTL"); v != "" {
		return v
	}
	return "supervisorctl"
}

func supervisor(args ...string) (string, error) {
	cmd := exec.Command(supervisorctl(), args...)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// Preflight validates a bundle and the host without changing anything.
func Preflight(args []string, out io.Writer) error {
	f := flag.NewFlagSet("hypernode preflight", flag.ContinueOnError)
	bundle := f.String("bundle", "", "bundle directory (agent/ contents)")
	asJSON := f.Bool("json", false, "machine-readable output")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *bundle == "" || f.NArg() != 0 {
		return errors.New("usage: observability-agent hypernode preflight --bundle DIR [--json]")
	}
	r := preflightReport{Project: *bundle}
	fail := func(name, format string, args ...any) {
		r.Checks = append(r.Checks, check{name, "failed", fmt.Sprintf(format, args...)})
	}
	pass := func(name, detail string) {
		r.Checks = append(r.Checks, check{name, "passed", detail})
	}

	s, err := LoadSettings(*bundle)
	if err != nil {
		fail("bundle", "%s", err)
		return emit(r, *asJSON, out)
	}
	r.Project = s.Project
	r.Root = s.AgentRoot

	if os.Geteuid() == 0 {
		fail("user", "run as the app user, not root")
	} else {
		pass("user", fmt.Sprintf("uid=%d", os.Geteuid()))
	}
	if _, err := supervisor("status"); err != nil {
		fail("supervisor", "supervisorctl status failed: %v", err)
	} else {
		pass("supervisor", "reachable")
	}
	if _, err := verifySHA256SUMS(filepath.Join(*bundle, "bin")); err != nil {
		fail("binaries", "%s", err)
	} else {
		pass("binaries", "SHA256SUMS verified")
	}
	for _, name := range []string{"collector.yaml", "scrape.yml", "supervisor.conf", "agent.env", "write-token"} {
		if _, err := os.Stat(filepath.Join(*bundle, name)); err != nil {
			fail("bundle-files", "missing %s", name)
		}
	}
	// The install step creates the agent root; preflight only checks that the
	// parent path is app-writable so install can proceed.
	parent := filepath.Dir(s.AgentRoot)
	if fi, err := os.Stat(parent); err != nil {
		fail("agent-root", "parent %s is not accessible: %v", parent, err)
	} else if !fi.IsDir() {
		fail("agent-root", "parent %s is not a directory", parent)
	} else {
		probe, err := os.CreateTemp(parent, ".preflight-probe-*")
		if err != nil {
			fail("agent-root", "parent %s is not writable: %v", parent, err)
		} else {
			path := probe.Name()
			probe.Close()
			os.Remove(path)
			pass("agent-root", fmt.Sprintf("%s is app-writable; %s will be created on install", parent, s.AgentRoot))
		}
	}
	if fi, err := os.Stat(s.MagentoRoot); err != nil {
		fail("magento", "Magento root %s is not readable: %v", s.MagentoRoot, err)
	} else if !fi.IsDir() {
		fail("magento", "Magento root is not a directory")
	} else {
		pass("magento", s.MagentoRoot)
	}
	// Central TLS reachability: the report keeps the origin, never a token.
	endpoint, err := centralEndpoint(*bundle)
	if err != nil {
		fail("central-tls", "%s", err)
	} else {
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Get(strings.TrimRight(endpoint, "/") + "/health")
		if err != nil {
			var certErr x509.UnknownAuthorityError
			if errors.As(err, &certErr) {
				// Reachable but the chain is not trusted; the host CA store
				// must validate the central certificate before install.
				fail("central-tls", "%s is reachable but its certificate is not trusted by this host", endpoint)
			} else {
				fail("central-tls", "cannot reach %s: %v", endpoint, err)
			}
		} else {
			resp.Body.Close()
			pass("central-tls", fmt.Sprintf("%s status %d", endpoint, resp.StatusCode))
		}
	}
	// Port availability: the bundle records its own port allocation in
	// scrape.yml (vmagent) and collector.yaml; both are loopback-bound.
	if ports, err := bundlePorts(*bundle); err != nil {
		fail("ports", "%s", err)
	} else {
		blocked := []string{}
		for name, port := range ports {
			ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if err != nil {
				blocked = append(blocked, fmt.Sprintf("%s:%d", name, port))
				continue
			}
			ln.Close()
		}
		if len(blocked) > 0 {
			sort.Strings(blocked)
			fail("ports", "unavailable loopback ports: %s", strings.Join(blocked, ", "))
		} else {
			pass("ports", "all allocated loopback ports are free")
		}
	}
	r.OK = true
	for _, c := range r.Checks {
		if c.Status == "failed" {
			r.OK = false
		}
	}
	return emit(r, *asJSON, out)
}

func emit(r preflightReport, asJSON bool, out io.Writer) error {
	if asJSON {
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(data))
		return err
	}
	fmt.Fprintf(out, "Preflight for %s (agent root %s):\n", r.Project, r.Root)
	for _, c := range r.Checks {
		mark := "PASS"
		if c.Status == "failed" {
			mark = "FAIL"
		}
		fmt.Fprintf(out, "  [%s] %s: %s\n", mark, c.Name, c.Detail)
	}
	if r.OK {
		fmt.Fprintln(out, "Preflight passed.")
	} else {
		fmt.Fprintln(out, "Preflight failed; nothing was changed.")
	}
	return nil
}

func centralEndpoint(bundle string) (string, error) {
	var c map[string]any
	if err := hostconfig.Read(filepath.Join(bundle, "collector.yaml"), &c); err != nil {
		return "", err
	}
	e, ok := c["exporters"].(map[string]any)
	if !ok {
		return "", errors.New("collector config has no exporters")
	}
	b, ok := e["otlp_http/backend"].(map[string]any)
	if !ok {
		return "", errors.New("collector config has no backend exporter")
	}
	endpoint, ok := b["endpoint"].(string)
	if !ok || !strings.HasPrefix(endpoint, "https://") {
		return "", errors.New("backend endpoint is not an HTTPS origin")
	}
	return endpoint, nil
}

// bundlePorts extracts the loopback listeners this bundle will bind.
func bundlePorts(bundle string) (map[string]int, error) {
	var scrape map[string]any
	if err := hostconfig.Read(filepath.Join(bundle, "scrape.yml"), &scrape); err != nil {
		return nil, err
	}
	jobs, ok := scrape["scrape_configs"].([]any)
	if !ok {
		return nil, errors.New("invalid scrape.yml")
	}
	var collector map[string]any
	if err := hostconfig.Read(filepath.Join(bundle, "collector.yaml"), &collector); err != nil {
		return nil, err
	}
	ext, ok := collector["extensions"].(map[string]any)
	if !ok {
		return nil, errors.New("invalid collector.yaml")
	}
	hc, ok := ext["health_check"].(map[string]any)
	if !ok {
		return nil, errors.New("missing collector health_check")
	}
	health, ok := hc["endpoint"].(string)
	if !ok {
		return nil, errors.New("missing health endpoint")
	}
	ports := map[string]int{}
	for _, j := range jobs {
		job, ok := j.(map[string]any)
		if !ok {
			continue
		}
		name, _ := job["job_name"].(string)
		statics, _ := job["static_configs"].([]any)
		if len(statics) == 0 {
			continue
		}
		static, _ := statics[0].(map[string]any)
		targets, _ := static["targets"].([]any)
		if len(targets) == 0 {
			continue
		}
		target, _ := targets[0].(string)
		if port := portOf(target); port > 0 {
			ports[name] = port
		}
	}
	if p := portOf(health); p > 0 {
		ports["health"] = p
	}
	receivers, ok := collector["receivers"].(map[string]any)
	if !ok {
		return nil, errors.New("invalid receivers")
	}
	otlp, ok := receivers["otlp"].(map[string]any)
	if !ok {
		return nil, errors.New("missing otlp receiver")
	}
	http2, ok := otlp["protocols"].(map[string]any)
	if !ok {
		return nil, errors.New("missing otlp protocols")
	}
	h, ok := http2["http"].(map[string]any)
	if !ok {
		return nil, errors.New("missing otlp http protocol")
	}
	if ep, ok := h["endpoint"].(string); ok {
		if p := portOf(ep); p > 0 {
			ports["otlp"] = p
		}
	}
	return ports, nil
}

func portOf(host string) int {
	i := strings.LastIndex(host, ":")
	if i < 0 {
		return -1
	}
	var port int
	if _, err := fmt.Sscanf(host[i+1:], "%d", &port); err != nil {
		return -1
	}
	return port
}

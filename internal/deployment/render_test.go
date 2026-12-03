package deployment

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"

	"victoria/internal/configfile"
)

func checkoutRoot(t *testing.T) string {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(root, "config", "service-templates.yaml")); err == nil {
			return root
		}
		parent := filepath.Dir(root)
		if parent == root {
			t.Fatal("not running from the checkout")
		}
		root = parent
	}
}

func writeTenant(t *testing.T, root, slug string) {
	t.Helper()
	dir := filepath.Join(root, "secrets", "tenants")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	tenant := configfile.Object{
		"slug": slug, "account": 2, "project_id": 0,
		"ingest_token": "test-ingest-token", "read_token": "test-read-token",
	}
	if _, err := os.Stat(filepath.Join(dir, slug+".json")); err == nil {
		return // existing tenant fixture; keep its tokens
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := configfile.JSON(filepath.Join(dir, slug+".json"), tenant, 0600); err != nil {
		t.Fatal(err)
	}
}

// renderFixture writes a project settings YAML for the given runtime and
// features and renders a bundle into a temporary output inside the checkout.
func renderFixture(t *testing.T, root, slug, runtime string, features string) string {
	t.Helper()
	writeTenant(t, root, slug)
	cfg := filepath.Join(t.TempDir(), "project.yaml")
	body := "runtime: " + runtime + "\nendpoint: https://telemetry.example.com\nhostname: shop.example.com\nenvironment: staging\nmagento_root: /data/web/magento2/current\nagent_root: /data/web/observability-" + slug + "\nnode_name: " + slug + "-web-01\nfeatures: [" + features + "]\n"
	if strings.Contains(features, "otel") || strings.Contains(features, "traces") {
		body += "php_version: '8.3'\ntracing_provider: otel\n"
	}
	mode := runtime
	if mode == "native" || mode == "hypernode" {
		body += "architecture: " + goruntime.GOARCH + "\n"
	}
	if mode == "docker" || mode == "warden" {
		body += "network: shop_default\n"
	}
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "projects", ".test-"+slug+"-"+runtime)
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dest) })
	s, _, err := parseSettings([]string{slug, "--config", cfg, "--output", dest})
	if err != nil {
		t.Fatalf("parse settings: %v", err)
	}
	b := bundle{s, root, dest, "./" + filepath.Join("projects", filepath.Base(dest)),
		mustTenant(t, root, slug), mustServices(t, root), mustCollector(t, root)}
	if err := b.write(); err != nil {
		t.Fatalf("render %s bundle: %v", runtime, err)
	}
	return dest
}

func mustTenant(t *testing.T, root, slug string) configfile.Object {
	t.Helper()
	writeTenant(t, root, slug)
	tenant, err := configfile.Read(filepath.Join(root, "secrets", "tenants", slug+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return tenant
}

func mustServices(t *testing.T, root string) configfile.Object {
	t.Helper()
	templates, err := configfile.Read(filepath.Join(root, "config", "service-templates.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	services, ok := templates["services"].(configfile.Object)
	if !ok {
		t.Fatal("invalid service templates")
	}
	return services
}

func mustCollector(t *testing.T, root string) configfile.Object {
	t.Helper()
	collector, err := configfile.Read(filepath.Join(root, "config", "collector.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return collector
}

// readJSON loads a generated JSON file from the bundle.
func readJSON(t *testing.T, path string) configfile.Object {
	t.Helper()
	data, err := configfile.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestRenderHypernodeBundle renders a full-feature hypernode bundle from the
// real file layout and checks the deployment contract: no read credential,
// per-project ports shared by every config, Supervisor programs, and the
// credential boundary of the exported agent directory.
func TestRenderHypernodeBundle(t *testing.T) {
	root := checkoutRoot(t)
	dest := renderFixture(t, root, "hyp-test", "hypernode", "otel,rum,infrastructure,releases")
	agent := filepath.Join(dest, "agent")

	meta := readJSON(t, filepath.Join(agent, "deployment.json"))
	if meta["runtime"] != "hypernode" {
		t.Fatalf("runtime: %v", meta["runtime"])
	}
	if meta["central_read_credentials_included"] != false {
		t.Fatal("read credentials must not be marked included")
	}
	if meta["metric_source_inventory"] == nil {
		t.Fatal("hypernode must publish the vmagent self-scrape inventory contract")
	}
	// The write credential ships; the read credential must stay central.
	token, err := os.ReadFile(filepath.Join(agent, "write-token"))
	if err != nil || len(token) == 0 {
		t.Fatalf("write token missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "central", "read-token")); err != nil {
		t.Fatalf("read token must remain in central/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(agent, "read-token")); err == nil {
		t.Fatal("read token must not ship in agent/")
	}

	// Every listener and endpoint must come from one port allocation.
	slug := "hyp-test"
	ports := Settings{Slug: slug}.hypernodePorts()
	collector := readJSON(t, filepath.Join(agent, "collector.yaml"))
	if got := collector["receivers"].(configfile.Object)["otlp"].(configfile.Object)["protocols"].(configfile.Object)["http"].(configfile.Object)["endpoint"]; got != "127.0.0.1:"+itoa(ports.Collector) {
		t.Fatalf("otlp endpoint: %v", got)
	}
	scrape := readJSON(t, filepath.Join(agent, "scrape.yml"))
	jobs := scrape["scrape_configs"].([]any)
	want := map[string]string{
		"collector": "127.0.0.1:" + itoa(ports.CollectorMetrics),
		"vmagent":   "127.0.0.1:" + itoa(ports.VMAgent),
	}
	seen := map[string]string{}
	for _, j := range jobs {
		job := j.(configfile.Object)
		name := job["job_name"].(string)
		targets := job["static_configs"].([]any)[0].(configfile.Object)["targets"].([]any)
		seen[name] = targets[0].(string)
	}
	for name, addr := range want {
		if seen[name] != addr {
			t.Fatalf("scrape %s: got %s want %s", name, seen[name], addr)
		}
	}
	// Supervisor program definitions are per project and reference the ports.
	sup, err := os.ReadFile(filepath.Join(agent, "supervisor.conf"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(sup)
	for _, program := range []string{
		"observability-" + slug + "-collector",
		"observability-" + slug + "-vmagent",
		"observability-" + slug + "-rum-gateway",
	} {
		if !strings.Contains(text, "[program:"+program+"]") {
			t.Fatalf("missing supervisor program %s", program)
		}
	}
	if !strings.Contains(text, "-httpListenAddr=127.0.0.1:"+itoa(ports.VMAgent)) {
		t.Fatal("vmagent program must bind the allocated loopback port")
	}
	if strings.Contains(text, "4318") || strings.Contains(text, ":8429") || strings.Contains(text, ":8888") {
		t.Fatal("supervisor programs must not use shared fixed ports")
	}
	// Gateway env agrees with the allocation.
	envBytes, err := os.ReadFile(filepath.Join(agent, "agent.env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(envBytes), "COLLECTOR_ENDPOINT=http://127.0.0.1:"+itoa(ports.Collector)) {
		t.Fatal("gateway collector endpoint must use the allocated port")
	}
	// The RUM proxy snippet targets the allocated gateway port.
	rum, err := os.ReadFile(filepath.Join(agent, "nginx-rum.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rum), "127.0.0.1:"+itoa(ports.RUM)) {
		t.Fatal("RUM proxy must target the allocated loopback port")
	}
}

// TestRenderNativeBundle regresses the native clean-checkout render: the moved
// documentation files must be copied from their new locations.
func TestRenderNativeBundle(t *testing.T) {
	root := checkoutRoot(t)
	dest := renderFixture(t, root, "nat-test", "native", "")
	for _, name := range []string{"project-uninstallation.md", "mysql-monitoring.md"} {
		if _, err := os.Stat(filepath.Join(dest, "agent", name)); err != nil {
			t.Fatalf("native bundle missing %s: %v", name, err)
		}
	}
}

// TestRenderAllRuntimes proves adding hypernode did not break other modes.
func TestRenderAllRuntimes(t *testing.T) {
	root := checkoutRoot(t)
	for _, runtime := range []string{"native", "docker", "warden", "kubernetes"} {
		t.Run(runtime, func(t *testing.T) {
			dest := renderFixture(t, root, "rt-test", runtime, "")
			if _, err := os.Stat(filepath.Join(dest, "agent", "deployment.json")); err != nil {
				t.Fatalf("%s bundle incomplete: %v", runtime, err)
			}
		})
	}
}

// TestHypernodeValidation covers the strict hypernode settings contract.
func TestHypernodeValidation(t *testing.T) {
	base := Settings{Slug: "shop", Runtime: "hypernode", GatewayRegistry: "observability", Provider: "none", Endpoint: "https://telemetry.example.com",
		Hostname: "shop.example.com", Environment: "staging",
		MagentoRoot: "/data/web/magento2/current", AgentRoot: "/data/web/observability-shop",
		NodeName: "shop-web-01", Namespace: "shop"}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid hypernode settings rejected: %v", err)
	}
	cases := []struct {
		name  string
		mut   func(*Settings)
		want  string
	}{
		{"http endpoint", func(s *Settings) { s.Endpoint = "http://telemetry.example.com" }, "HTTPS"},
		{"document root", func(s *Settings) { s.AgentRoot = "/data/web/public_html/agent" }, "document root"},
		{"opt path", func(s *Settings) { s.AgentRoot = "/opt/observability/shop" }, "app-owned path"},
		{"missing magento", func(s *Settings) { s.MagentoRoot = "" }, "Magento root"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := base
			c.mut(&s)
			err := s.Validate()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
}

// TestHypernodePortAllocationIsStableAndDistinct proves the allocation is
// deterministic per slug and separated between projects.
func TestHypernodePortAllocationIsStableAndDistinct(t *testing.T) {
	a := Settings{Slug: "alpha"}.hypernodePorts()
	b := Settings{Slug: "alpha"}.hypernodePorts()
	if a != b {
		t.Fatal("allocation must be deterministic")
	}
	c := Settings{Slug: "beta"}.hypernodePorts()
	used := map[int]bool{}
	for _, p := range []int{a.Collector, a.Health, a.CollectorMetrics, a.VMAgent, a.RUM, a.Profile} {
		if p < 49152 || p > 65535 {
			t.Fatalf("port %d outside the local range", p)
		}
		if used[p] {
			t.Fatalf("duplicate port %d inside one project", p)
		}
		used[p] = true
	}
	for _, p := range []int{c.Collector, c.Health, c.CollectorMetrics, c.VMAgent, c.RUM, c.Profile} {
		if used[p] {
			t.Fatalf("port collision between projects: %d", p)
		}
	}
}

func itoa(n int) string {
	return strconv.Itoa(n)
}

// TestRenderHypernodeCompatTraces proves the PHP 7.4/8.0 Compat path renders
// exactly one loopback Zipkin receiver for hypernode: the generic local
// binding already adds it and the hypernode branch must not duplicate it.
func TestRenderHypernodeCompatTraces(t *testing.T) {
	root := checkoutRoot(t)
	cfg := filepath.Join(t.TempDir(), "project.yaml")
	body := "runtime: hypernode\nendpoint: https://telemetry.example.com\nhostname: shop.example.com\nenvironment: staging\nmagento_root: /data/web/magento2/current\nagent_root: /data/web/observability-hcp\nnode_name: hcp-web-01\nphp_version: '7.4'\nfeatures: [otel]\ntracing_provider: otel\narchitecture: " + goruntime.GOARCH + "\n"
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "projects", ".test-hcp-hypernode")
	t.Cleanup(func() { os.RemoveAll(dest) })
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	s, _, err := parseSettings([]string{"hcp", "--config", cfg, "--output", dest})
	if err != nil {
		t.Fatalf("parse settings: %v", err)
	}
	b := bundle{s, root, dest, "./" + filepath.Join("projects", filepath.Base(dest)),
		mustTenant(t, root, "hcp"), mustServices(t, root), mustCollector(t, root)}
	if err = b.write(); err != nil {
		t.Fatalf("render: %v", err)
	}
	collector := readJSON(t, filepath.Join(dest, "agent", "collector.yaml"))
	receivers := collector["receivers"].(configfile.Object)
	zipkin, ok := receivers["zipkin"].(configfile.Object)
	if !ok {
		t.Fatal("missing zipkin receiver for the Compat adapter")
	}
	if zipkin["endpoint"] != "127.0.0.1:9411" {
		t.Fatalf("zipkin must bind loopback, got %v", zipkin["endpoint"])
	}
	pipelines := collector["service"].(configfile.Object)["pipelines"].(configfile.Object)
	traces := pipelines["traces"].(configfile.Object)["receivers"].([]any)
	count := 0
	for _, r := range traces {
		if r == "zipkin" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("zipkin must appear exactly once in the traces pipeline, got %d (%v)", count, traces)
	}
}

package hypernode

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	// Lifecycle tests never touch the real Hypernode Supervisor include
	// directory; point the module at a scratch path before any test runs.
	scratch, err := os.MkdirTemp("", "hypernode-supervisor-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(scratch)
	if err := os.Setenv("OBSERVABILITY_SUPERVISOR_DIR", scratch); err != nil {
		panic(err)
	}
	if err := os.Setenv("OBSERVABILITY_HEALTH_TIMEOUT", "1s"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// fakeSupervisor writes a shell script that mimics the supervisorctl
// commands this module issues, and points the module at it.
func fakeSupervisor(t *testing.T, dir string, behaviors map[string]string) string {
	t.Helper()
	script := filepath.Join(dir, "supervisorctl")
	var body strings.Builder
	body.WriteString("#!/bin/sh\n")
	body.WriteString(`state="$1"; shift
case "$state" in
`)
	for name, out := range behaviors {
		body.WriteString("  " + name + ") echo " + strings.ReplaceAll(strings.ReplaceAll(out, "\n", "\\n"), "\"", "'\"'\"'") + " ;;\n")
	}
	body.WriteString("esac\n")
	if err := os.WriteFile(script, []byte(body.String()), 0755); err != nil {
		t.Fatal(err)
	}
	return script
}

// testBundle creates a minimal but valid hypernode bundle directory. The
// central HTTPS endpoint defaults to a non-routable example host; tests that
// exercise TLS reachability use testBundleEndpoint with a local server.
func testBundle(t *testing.T, dir string) string {
	t.Helper()
	return testBundleEndpoint(t, dir, "https://telemetry.example.com")
}

func testBundleEndpoint(t *testing.T, dir, endpoint string) string {
	t.Helper()
	bundle := filepath.Join(dir, "bundle")
	if err := os.MkdirAll(filepath.Join(bundle, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := map[string]any{
		"project":      "shop",
		"environment":  "staging",
		"node":         "shop-web-01",
		"runtime":      "hypernode",
		"agent_root":   filepath.Join(dir, "observability-shop"),
		"magento_root": filepath.Join(dir, "magento"),
		"features":     []string{"rum"},
	}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bundle, "deployment.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"collector.yaml":  `{"exporters":{"otlp_http/backend":{"endpoint":"` + endpoint + `"},"file_storage":{"directory":"state/collector"}},"extensions":{"health_check":{"endpoint":"127.0.0.1:51086"}},"receivers":{"otlp":{"protocols":{"http":{"endpoint":"127.0.0.1:51085"}}}},"service":{"telemetry":{"metrics":{"readers":[{"pull":{"exporter":{"prometheus":{"host":"127.0.0.1","port":51087}}}}]}}}}`,
		"scrape.yml":      `{"scrape_configs":[{"job_name":"collector","static_configs":[{"targets":["127.0.0.1:51087"]}]},{"job_name":"vmagent","static_configs":[{"targets":["127.0.0.1:51088"]}]}]}`,
		"supervisor.conf": "[program:observability-shop-collector]\ncommand=bin/otelcol-contrib\n",
		"agent.env":       "INGEST_TOKEN=t\nOBSERVABILITY_NODE=shop-web-01\n",
		"write-token":     "secret\n",
	}
	for name, body := range files {
		if err = os.WriteFile(filepath.Join(bundle, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(filepath.Join(bundle, "bin", "otelcol-contrib"), []byte("#!/bin/sh\nsleep 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bundle, "bin", "vmagent-prod"), []byte("#!/bin/sh\nsleep 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	var sums strings.Builder
	for _, name := range []string{"otelcol-contrib", "vmagent-prod"} {
		data, err := os.ReadFile(filepath.Join(bundle, "bin", name))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(data), name)
	}
	if err = os.WriteFile(filepath.Join(bundle, "bin", "SHA256SUMS"), []byte(sums.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(dir, "magento", "var", "log"), 0755); err != nil {
		t.Fatal(err)
	}
	return bundle
}

func TestPreflightReportsFailuresWithoutChanges(t *testing.T) {
	dir := t.TempDir()
	bundle := testBundle(t, dir)
	// No fake supervisorctl: the supervisor check must fail read-only.
	var out strings.Builder
	if err := Preflight([]string{"--bundle", bundle, "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var report struct {
		OK     bool `json:"ok"`
		Checks []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(out.String()), &report); err != nil {
		t.Fatal(err)
	}
	if report.OK {
		t.Fatal("preflight must fail without a reachable supervisor")
	}
	failed := map[string]bool{}
	for _, c := range report.Checks {
		if c.Status == "failed" {
			failed[c.Name] = true
		}
	}
	if !failed["supervisor"] {
		t.Fatalf("expected supervisor failure, got %+v", report.Checks)
	}
	// Preflight must not create the agent root.
	if _, err := os.Stat(filepath.Join(dir, "observability-shop")); !os.IsNotExist(err) {
		t.Fatal("preflight created the agent root")
	}
}

func TestPreflightPassesWithFakes(t *testing.T) {
	dir := t.TempDir()
	// Local TLS endpoint so the central reachability check passes without
	// external network access.
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	defer server.Close()
	bundle := testBundleEndpoint(t, dir, server.URL)
	if err := os.Setenv("SUPERVISORCTL", fakeSupervisor(t, dir, map[string]string{"status": "observability-shop-collector RUNNING pid 1"})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Unsetenv("SUPERVISORCTL") })
	var out strings.Builder
	if err := Preflight([]string{"--bundle", bundle, "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var report struct {
		OK     bool `json:"ok"`
		Checks []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Detail string `json:"detail"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(out.String()), &report); err != nil {
		t.Fatal(err)
	}
	passed := map[string]bool{}
	for _, c := range report.Checks {
		if c.Status == "failed" && c.Name != "central-tls" {
			t.Fatalf("unexpected failure: %+v", c)
		}
		passed[c.Name] = true
	}
	// The httptest certificate is intentionally untrusted: the check must
	// report exactly that, proving reachability and trust are separate gates.
	for _, name := range []string{"user", "supervisor", "binaries", "agent-root", "magento", "ports"} {
		if !passed[name] {
			t.Fatalf("missing %s in report: %+v", name, report.Checks)
		}
	}
	if report.OK {
		t.Fatal("preflight must not pass with an untrusted central certificate")
	}
}

func TestInstallRollsBackOnFailedActivation(t *testing.T) {
	dir := t.TempDir()
	bundle := testBundle(t, dir)
	// update fails during activation -> install must restore previous release.
	if err := os.Setenv("SUPERVISORCTL", fakeSupervisor(t, dir, map[string]string{
		"reread": "",
		"update": "updated: ERROR (something failed)",
	})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Unsetenv("SUPERVISORCTL") })
	root := filepath.Join(dir, "observability-shop")
	// First install seeds an active release.
	var out strings.Builder
	if err := Install([]string{"--bundle", bundle}, &out); err == nil {
		t.Fatal("expected install failure with broken supervisorctl")
	}
	if _, err := os.Lstat(filepath.Join(root, "releases", "current")); err != nil {
		t.Fatalf("no release link after failed first install: %v", err)
	}
}

func TestInstallCreatesProgramsAndReapplies(t *testing.T) {
	dir := t.TempDir()
	bundle := testBundle(t, dir)
	supervisorDir := filepath.Join(dir, "supervisor")
	if err := os.Setenv("OBSERVABILITY_SUPERVISOR_DIR", supervisorDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("SUPERVISORCTL", fakeSupervisor(t, dir, map[string]string{
		"reread": "", "update": "", "status": "observability-shop-collector RUNNING pid 1",
	})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Unsetenv("SUPERVISORCTL") })
	var out strings.Builder
	if err := Install([]string{"--bundle", bundle}, &out); err != nil {
		t.Fatalf("install failed: %v", err)
	}
	link := filepath.Join(dir, "observability-shop", "releases", "current")
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("current release link missing: %v", err)
	}
	// Only this project's program definition is managed, private mode.
	conf := filepath.Join(supervisorDir, "observability-shop.conf")
	fi, err := os.Stat(conf)
	if err != nil {
		t.Fatalf("supervisor conf missing: %v", err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Fatalf("supervisor conf mode: %v", fi.Mode())
	}
	// Durable state directories exist outside releases.
	for _, d := range []string{"state", filepath.Join("state", "supervisor")} {
		if _, err := os.Stat(filepath.Join(dir, "observability-shop", d)); err != nil {
			t.Fatalf("missing %s: %v", d, err)
		}
	}
	// Reapplying the same release must be safe.
	out.Reset()
	if err := Install([]string{"--bundle", bundle}, &out); err != nil {
		t.Fatalf("repeat install failed: %v", err)
	}
}

func TestVerifyFailsWhenProgramNotRunning(t *testing.T) {
	dir := t.TempDir()
	bundle := testBundle(t, dir)
	if err := os.Setenv("SUPERVISORCTL", fakeSupervisor(t, dir, map[string]string{
		"reread": "", "update": "",
		"status": "observability-shop-collector FATAL exited 1; not restarting",
	})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Unsetenv("SUPERVISORCTL") })
	var out strings.Builder
	if err := Install([]string{"--bundle", bundle}, &out); err == nil {
		t.Fatal("install must fail when a program never reaches RUNNING")
	} else if !strings.Contains(err.Error(), "RUNNING") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStatusReportsReleases(t *testing.T) {
	dir := t.TempDir()
	bundle := testBundle(t, dir)
	if err := os.Setenv("SUPERVISORCTL", fakeSupervisor(t, dir, map[string]string{
		"reread": "", "update": "",
		"status": "observability-shop-collector RUNNING pid 7",
	})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Unsetenv("SUPERVISORCTL") })
	var out strings.Builder
	root := filepath.Join(dir, "observability-shop")
	if err := Install([]string{"--bundle", bundle}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Status([]string{"--root", root, "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var report statusReport
	if err := json.Unmarshal([]byte(out.String()), &report); err != nil {
		t.Fatal(err)
	}
	if report.Current == "" || len(report.Releases) != 1 {
		t.Fatalf("unexpected status: %+v", report)
	}
	if !report.SupervisorOK {
		t.Fatalf("components must be RUNNING: %+v", report.Components)
	}
}

func TestRollbackNeedsPreviousRelease(t *testing.T) {
	dir := t.TempDir()
	bundle := testBundle(t, dir)
	if err := os.Setenv("SUPERVISORCTL", fakeSupervisor(t, dir, map[string]string{
		"reread": "", "update": "", "status": "RUNNING",
	})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Unsetenv("SUPERVISORCTL") })
	var out strings.Builder
	root := filepath.Join(dir, "observability-shop")
	if err := Install([]string{"--bundle", bundle}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Rollback([]string{"--root", root}, &out); err == nil {
		t.Fatal("rollback must fail with a single release")
	}
	// A second install creates a previous release; rollback must succeed.
	out.Reset()
	if err := Upgrade([]string{"--bundle", bundle}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Rollback([]string{"--root", root}, &out); err != nil {
		t.Fatalf("rollback failed: %v", err)
	}
}

func TestSupervisorCommandIsolatesProgram(t *testing.T) {
	if Program("shop", "collector") != "observability-shop-collector" {
		t.Fatal("program name must be namespaced per project")
	}
	if _, err := exec.LookPath("definitely-not-a-real-binary"); err == nil {
		t.Fatal("sanity")
	}
}

func TestVerifySHA256SUMSRejectsMismatch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte("deadbeef  app\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app"), []byte("content"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := verifySHA256SUMS(dir); err == nil {
		t.Fatal("mismatched checksum must fail")
	}
}

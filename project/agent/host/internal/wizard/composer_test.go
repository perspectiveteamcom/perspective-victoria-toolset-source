package wizard

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"victoria/observability-agent/internal/hostconfig"
)

func TestComposerHandoff(t *testing.T) {
	root := t.TempDir()
	lock := `{"name":"perspective/module-observability-otel","constraint":"1.2.3","reference":"1234567890123456789012345678901234567890"}`
	if err := os.WriteFile(filepath.Join(root, "otel-fork.json"), []byte(lock), 0600); err != nil {
		t.Fatal(err)
	}
	c := hostconfig.Settings{"agent_root": root, "user": "shop", "php_bin": "/usr/bin/php8.2", "features": "otel", "server_module": "ObservabilityOtel"}
	var output bytes.Buffer
	w := New(root, "", "", c, strings.NewReader(""), &output, io.Discard)
	if err := w.composer(); err != nil || strings.Contains(output.String(), "composer.phar require") {
		t.Fatalf("unprepared project received install instructions: %q, %v", output.String(), err)
	}
	output.Reset()
	c["prepared"], c["php_runtime_ready"] = "yes", "yes"
	if err := w.composer(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"run-cli", "/usr/bin/php8.2", "perspective/module-observability-otel:1.2.3", "setup --finish"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("missing %q in %q", want, output.String())
		}
	}
	output.Reset()
	c["features"], c["server_module"] = "", ""
	if err := w.composer(); err != nil || !strings.Contains(output.String(), "setup --finish") || strings.Contains(output.String(), "composer.phar require") {
		t.Fatalf("unexpected handoff without Magento packages: %q, %v", output.String(), err)
	}
}

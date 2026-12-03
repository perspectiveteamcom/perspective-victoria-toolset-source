package wizard

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"victoria/observability-agent/internal/hostconfig"
)

func TestNewBundleAppliesSelectedFeatures(t *testing.T) {
	bundle := hostconfig.Settings{"features": "otel,rum,profiles,infrastructure", "tracing_provider": "otel", "server_module": "ObservabilityOtel", "php_version": "8.2", "trace_sample_rate": "0.1"}
	saved := hostconfig.Settings{"features": "otel,infrastructure", "tracing_provider": "otel", "server_module": "ObservabilityOtel", "php_version": "8.2", "trace_sample_rate": "0.1", "prepared": "yes", "php_runtime_ready": "yes", "finished": "yes", "fpm_pool": "shop", "runtime_applied": "yes"}
	got := bundleSettings(bundle, saved)
	if !got.Has("rum") || !got.Has("profiles") || got["prepared"] != "no" ||
		got["finished"] != "no" || got["php_runtime_ready"] != "no" || got["fpm_pool"] != "shop" || got["runtime_applied"] != "yes" {
		t.Fatal(got)
	}

	saved["features"] = "profiles,infrastructure,traces,rum"
	if got := bundleSettings(bundle, saved); got["finished"] != "yes" {
		t.Fatalf("the same features with a different order and tracing alias reset finished state: %v", got)
	}
	bundle["features"] = "otel"
	if got := bundleSettings(bundle, saved); got.Has("profiles") || got.Has("rum") || got["prepared"] != "no" {
		t.Fatalf("features removed in the bundle remained active: %v", got)
	}
}

func TestMagentoFeaturesBeforeSkippingDeployment(t *testing.T) {
	dir := t.TempDir()
	fake := `#!/bin/sh
case "$*" in
  *"module:status --enabled"*) printf '%s\n' "$TEST_MODULES" ;;
  *"config:show observability/browser/enabled"*) printf '%s\n' "$TEST_RUM" ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "runuser"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	c := hostconfig.Settings{"features": "rum,profiles", "magento_root": dir, "user": "shop", "php_bin": "/usr/bin/php8.2"}
	w := New(dir, dir, dir, c, strings.NewReader(""), io.Discard, io.Discard)
	t.Setenv("TEST_MODULES", "Magento_Config")
	if err := w.checkMagentoFeatures(); err == nil || !strings.Contains(err.Error(), "Perspective_Observability") {
		t.Fatalf("inactive base module: %v", err)
	}
	t.Setenv("TEST_MODULES", "Magento_Config\nPerspective_Observability")
	t.Setenv("TEST_RUM", "0")
	if err := w.checkMagentoFeatures(); err == nil || !strings.Contains(err.Error(), "observability/browser/enabled") {
		t.Fatalf("disabled RUM: %v", err)
	}
	t.Setenv("TEST_RUM", "1")
	if err := w.checkMagentoFeatures(); err != nil {
		t.Fatal(err)
	}
	c["features"] = "profiles"
	t.Setenv("TEST_RUM", "0")
	if err := w.checkMagentoFeatures(); err != nil {
		t.Fatalf("CPU profiling alone must not require RUM: %v", err)
	}
}

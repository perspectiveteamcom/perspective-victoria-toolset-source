package fpm

import (
	"testing"

	"victoria/observability-agent/internal/hostconfig"
)

func TestAddProfilesToActiveOtelPool(t *testing.T) {
	c := hostconfig.Settings{"project": "shop-stage", "server_module": "ObservabilityOtel", "features": "otel,profiles"}
	d := map[string]any{"opentelemetry": "1.4.2", "hook": true, "service": "shop-stage-magento", "autoload": "true", "sdk_disabled": "false"}
	if err := verifyRuntime(c, d, "prepare"); err != nil {
		t.Fatal(err)
	}
	if err := verifyRuntime(c, d, "telemetry"); err == nil {
		t.Fatal("finished without Excimer")
	}
	d["excimer"] = "1.2.5"
	if err := verifyRuntime(c, d, "telemetry"); err == nil {
		t.Fatal("finished without the profiling environment")
	}
	d["profiling_enabled"] = "true"
	if err := verifyRuntime(c, d, "telemetry"); err != nil {
		t.Fatal(err)
	}
}

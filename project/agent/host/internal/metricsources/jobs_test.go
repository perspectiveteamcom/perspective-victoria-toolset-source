package metricsources

import (
	"path/filepath"
	"testing"

	"victoria/observability-agent/internal/hostconfig"
)

func TestReconcileUpgradesLegacyServiceScrape(t *testing.T) {
	active, staged := t.TempDir(), t.TempDir()
	settings := hostconfig.Settings{"project": "shop-prod", "agent_root": active, "metric_opensearch": "yes"}
	oldJobs := generated(settings)
	delete(oldJobs[0], "scrape_interval")
	for _, dir := range []string{active, staged} {
		if err := hostconfig.JSON(filepath.Join(dir, "scrape.yml"), obj{"scrape_configs": oldJobs}); err != nil {
			t.Fatal(err)
		}
	}
	selected := generated(settings)
	next, err := reconcile(settings, settings, staged, selected)
	if err != nil {
		t.Fatal(err)
	}
	if got := next.byName["opensearch"]["scrape_interval"]; got != "10s" {
		t.Fatalf("OpenSearch scrape interval = %v, want 10s", got)
	}
}

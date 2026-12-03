// Package testinstallation provides access to an opt-in setup checkout for integration tests.
package testinstallation

import (
	"os"
	"path/filepath"
	"testing"
)

func Root(t *testing.T) string {
	t.Helper()
	root := os.Getenv("VICTORIA_TEST_INSTALLATION")
	if root == "" {
		t.Skip("set VICTORIA_TEST_INSTALLATION to a setup checkout with the runtime installed")
	}
	if !filepath.IsAbs(root) {
		t.Fatal("VICTORIA_TEST_INSTALLATION must be an absolute path")
	}
	for _, name := range []string{"config/service-templates.yaml", "libexec/manifest.json"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

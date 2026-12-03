package manager

import (
	"os"
	"path/filepath"
	"testing"

	"victoria/internal/configfile"
	"victoria/internal/testinstallation"
)

// TestVerifyBundleAcceptsHypernodeArchive proves the archive-verification gate
// used by the interactive export accepts a freshly rendered hypernode bundle:
// the agent executable, gateways and release-marker must match the release
// manifest for the recorded architecture.
func TestVerifyBundleAcceptsHypernodeArchive(t *testing.T) {
	root := testinstallation.Root(t)
	source := filepath.Join(root, "projects", "verification-tenant", "agent")
	if _, err := os.Stat(source); err != nil {
		t.Skip("render the verification bundle first")
	}
	dir := t.TempDir()
	err := filepath.WalkDir(source, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Join(dir, filepath.Dir(rel)), 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, rel), data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := configfile.Read(filepath.Join(dir, "deployment.json"))
	if err != nil {
		t.Fatal(err)
	}
	if metadata["runtime"] != "hypernode" {
		t.Fatalf("expected hypernode bundle, got %v", metadata["runtime"])
	}
	if err = verifyBundle(root, dir, metadata); err != nil {
		t.Fatalf("hypernode archive verification failed: %v", err)
	}
}

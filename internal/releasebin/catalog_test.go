package releasebin

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyRejectsCorruptionBeforeReplacingDestination(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "libexec")
	rel := Path("observability-agent", "arm64")
	source := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(source), 0755); err != nil {
		t.Fatal(err)
	}
	body := []byte("arm64 fixture")
	manifest := fmt.Sprintf("{%q:%q}", rel, fmt.Sprintf("%x", sha256.Sum256(body)))
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, body, 0755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "bundle", "observability-agent")
	if err := Copy(root, "observability-agent", dest, "arm64"); err != nil {
		t.Fatal(err)
	}
	if err := Verify(root, dest, "observability-agent", "arm64"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("corrupted"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := Copy(root, "observability-agent", dest, "arm64"); err == nil {
		t.Fatal("accepted corrupt binary")
	}
	if err := Verify(root, dest, "observability-agent", "arm64"); err != nil {
		t.Fatal("overwrote good destination", err)
	}
	if err := Copy(root, "observability-agent", dest, "amd64"); err == nil {
		t.Fatal("accepted missing architecture")
	}
}

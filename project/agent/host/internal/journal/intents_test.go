package journal

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRestorePreservesOperatorEditsAndMetadata(t *testing.T) {
	root := t.TempDir()
	backup := filepath.Join(root, "backup")
	dest := filepath.Join(root, "live", "config")
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(backup, "files", dest)
	if err := os.MkdirAll(filepath.Dir(original), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dest, original} {
		if err := os.WriteFile(p, []byte("before"), 0640); err != nil {
			t.Fatal(err)
		}
		if err := unix.Setxattr(p, "user.test", []byte("original"), 0); err != nil {
			t.Fatal(err)
		}
	}
	next := filepath.Join(root, "pending")
	if err := os.WriteFile(next, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(backup, next, dest, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("operator"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Restore(backup); err == nil {
		t.Fatal("overwrote operator edit")
	}
	data, err := os.ReadFile(dest)
	if err != nil || string(data) != "operator" {
		t.Fatal(string(data), err)
	}
	if err := os.WriteFile(dest, []byte("after"), 0644); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 2; n++ {
		if err := Restore(backup); err != nil {
			t.Fatal(err)
		}
	}
	if err := Check(backup); err != nil {
		t.Fatal(err)
	}
}

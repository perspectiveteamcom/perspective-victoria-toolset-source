package setupupdate

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeLegacyAndRejectTampering(t *testing.T) {
	root := t.TempDir()
	src, target := filepath.Join(root, "update"), filepath.Join(root, "agent")
	for _, p := range []string{src, target} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	put := func(dir, k, v string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"setup.sh", "setup-support.py", "rum-gateway.py"} {
		put(target, name, "historical installer")
	}
	put(target, "deployment.json", `{"project":"test-shop"}`)
	var sums strings.Builder
	for k := range modes {
		put(src, k, k)
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256([]byte(k)), k)
	}
	put(src, "SHA256SUMS", sums.String())
	run := func() error {
		return apply(context.Background(), src, target, filepath.Join(root, "state"), filepath.Join(root, "lock"), io.Discard)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if b, e := os.ReadFile(filepath.Join(target, "rum-gateway")); e != nil || string(b) != "rum-gateway" {
		t.Fatal("missing replacement for old gateway")
	}
	backups, _ := filepath.Glob(filepath.Join(target, ".setup-before-update-*"))
	if len(backups) != 1 {
		t.Fatal("non-idempotent update")
	}
	put(src, "run-with-telemetry", "tamper")
	if err := run(); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(target, "run-with-telemetry"))
	if err != nil || string(data) != "run-with-telemetry" {
		t.Fatal("changed binary following checksum failure")
	}
}

package provision

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeNativeGatewayUnit(t *testing.T) {
	source := t.TempDir()
	service := "observability-shop-rum.service"
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(source, name), []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("rum-gateway.py", "old program", 0644)
	write(service, "[Service]\nExecStart=/opt/python /opt/old/rum-gateway.py\n", 0644)
	old := settings{"agent_root": "/opt/old", "bin_dir": "/usr/local/bin"}
	next := settings{"project": "shop", "agent_root": "/opt/shop", "bin_dir": "/usr/local/bin"}
	if err := stageCopy(source, t.TempDir(), old, next); err == nil {
		t.Fatal("accepted old unit without a replacement")
	}
	write("rum-gateway", "native test payload", 0755)
	dest := t.TempDir()
	if err := stageCopy(source, dest, old, next); err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(filepath.Join(dest, service))
	if err != nil || !strings.Contains(string(unit), "ExecStart=/opt/shop/rum-gateway\n") {
		t.Fatal(string(unit), err)
	}
	if _, err = os.Lstat(filepath.Join(dest, "rum-gateway.py")); !os.IsNotExist(err) {
		t.Fatal("copied retired gateway")
	}
}

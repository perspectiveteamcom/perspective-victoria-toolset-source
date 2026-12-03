package phpstage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateConfiguration(t *testing.T) {
	in := []byte("memory_limit=512M\nextension=opentelemetry.so\nextension=pdo_mysql.so\n")
	got, err := privateINI(in)
	if err != nil || string(got) != "memory_limit=512M\nextension=pdo_mysql.so\n" {
		t.Fatal(string(got), err)
	}
	for _, s := range []string{"auto_prepend_file=/tmp/a.php\n", "extension=${TRACER}.so\n"} {
		if _, err := privateINI([]byte(s)); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	root := t.TempDir()
	conf := filepath.Join(root, "php")
	if err := os.Mkdir(conf, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "outside.ini")
	if err := os.WriteFile(source, in, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(conf, "escaped.ini")
	if err := os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readConfig(link, conf); err == nil {
		t.Fatal("accepted an INI symlink outside the selected root")
	}
	if err := stageDir(conf, 0700, func(string) error { return nil }); err == nil {
		t.Fatal("replaced existing destination")
	}
	data, err := os.ReadFile(link)
	if err != nil || !bytes.Equal(in, data) {
		t.Fatal("changed existing configuration")
	}
}

func TestHistoricalReceipt(t *testing.T) {
	got := tree{SHA: "digest", Files: 2, Upstream: "upstream", UpstreamFiles: 1}
	old := object{"sha256": "digest", "file_count": float64(2), "upstream_sha256": "upstream", "upstream_file_count": float64(1)}
	if !same(old, got) {
		t.Fatal("identical historical receipt rejected")
	}
	old["file_count"] = float64(3)
	if same(old, got) {
		t.Fatal("changed receipt accepted")
	}
}

package inventory

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"victoria/observability-agent/internal/hostconfig"
)

func TestInventoryOmitsSecretsAndExternalIncludes(t *testing.T) {
	root := t.TempDir()
	pool := filepath.Join(root, "pool")
	if err := os.Mkdir(pool, 0700); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(root, "fpm.conf")
	for path, data := range map[string]string{main: "include=" + pool + "/*.conf\ninclude=" + root + "/private.conf\n", filepath.Join(pool, "shop.conf"): "[shop]\nlisten=127.0.0.1:9000\nenv[PASS]=secret-example\n", filepath.Join(root, "private.conf"): "[private]\nlisten=secret-example\n", filepath.Join(root, "nginx.conf"): "http { include private/*.conf; server { proxy_pass http://user:secret-example@shop.invalid/private; access_log /secret-example if=$enabled; } }"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := hostconfig.JSON(filepath.Join(root, "deployment.json"), map[string]string{"project": "test-shop", "fpm_pool": "shop", "fpm_bin": "/unavailable", "fpm_config": main, "fpm_pool_dir": pool, "nginx_main": filepath.Join(root, "nginx.conf"), "nginx_bin": "/unavailable", "password": "secret-example"}); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := Collect(root, filepath.Join(root, "absent"), "", &b); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "secret-example") {
		t.Fatal("inventory disclosed private data")
	}
	var v struct {
		Status string
		Pools  map[string]map[string]string `json:"fpm_pools_on_disk"`
	}
	if err := json.Unmarshal(b.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Status != "partial" || v.Pools["shop"]["listen"] != "127.0.0.1:9000" || len(v.Pools) != 1 {
		t.Fatalf("unexpected inventory: %+v", v)
	}
}

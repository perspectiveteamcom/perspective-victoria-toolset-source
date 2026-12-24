package wizard

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"victoria/observability-agent/internal/hostconfig"
)

func cronFixture(t *testing.T, dir, file, text string) {
	t.Helper()
	if err := hostconfig.Write(filepath.Join(dir, file), []byte(text), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestCronMetricsFromNativeSetup(t *testing.T) {
	dir := t.TempDir()
	cronFixture(t, dir, "php", "#!/bin/sh\necho 8.3\n")
	cronFixture(t, dir, "app/etc/env.php", "")
	cronFixture(t, dir, "runuser", `#!/bin/sh
[ "$1" = -u ] && [ "$2" = nobody ] || exit 1
echo '{"cron_db_host":"mysql.internal:3307","cron_db_name":"shop","cron_table_prefix":"mx_","cron_db_user":"unexpected","cron_db_password":"app-secret"}'
`)
	t.Setenv("PATH", dir)
	c := hostconfig.Settings{"magento_root": dir, "user": "nobody", "php_bin": filepath.Join(dir, "php"), "agent_root": dir}
	// Accept the existing PHP settings, decline cron wrapping, enable SQL.
	input := strings.Repeat("\n", 21) + "no\nyes\n" + strings.Repeat("\n", 6) + "db-secret\n\n\n"
	var output bytes.Buffer
	w := New(dir, dir, dir, c, strings.NewReader(input), &output, io.Discard)
	if err := w.base(); err != nil {
		t.Fatalf("%v\n%s", err, output.String())
	}
	for k, want := range map[string]string{
		"cron": "no", "cron_metrics": "yes", "cron_db_host": "mysql.internal", "cron_db_tcp": "3307",
		"cron_table_prefix": "mx_", "cron_db_name": "shop", "cron_db_user": "observability_cron", "cron_db_tls": "yes",
	} {
		if c[k] != want {
			t.Errorf("%s = %q, want %q", k, c[k], want)
		}
	}
	if c["cron_db_password"] != "db-secret" || strings.Contains(output.String(), "secret") || strings.Contains(output.String(), "unexpected") {
		t.Fatal("unexpected credential source or credential in terminal output")
	}
	c["prepared"], c["php_runtime_ready"] = "yes", "yes"
	if err := w.composer(); err != nil || !strings.Contains(output.String(), "perspective/module-observability:^1.2") {
		t.Fatalf("missing cron dependency: %v", err)
	}
	if err := w.save(w.settingsPath()); err != nil {
		t.Fatal(err)
	}
	saved, err := hostconfig.Load(w.settingsPath())
	if err != nil || saved["cron_metrics"] != "yes" || saved["cron_db_password"] != "db-secret" {
		t.Fatal("cron settings not saved")
	}
	if st, err := os.Stat(w.settingsPath()); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("settings must remain private")
	}
}

func TestCronMetricsChoices(t *testing.T) {
	dir := t.TempDir()
	var output bytes.Buffer
	c := hostconfig.Settings{"magento_root": dir, "mysql_password": "exporter-secret", "cron": "yes"}
	prompt := func(input string) error {
		return New(dir, dir, dir, c, strings.NewReader(input), &output, io.Discard).configureCronMetrics()
	}
	if err := prompt("\n"); err != nil || c["cron_metrics"] != "no" || strings.Contains(output.String(), "Пароль") {
		t.Fatal("SQL collection must be opt-in")
	}
	if err := prompt("yes\n\n\nshop\nmx_\n\n\n\n"); err == nil {
		t.Fatal("accepted empty password or reused exporter credentials")
	}
	if err := prompt("yes\n\n\nshop\nmx_\n\n\nold-secret\n"); err != nil || c["cron_db_tls"] != "no" {
		t.Fatalf("loopback defaults: %v", err)
	}
	if err := prompt("\n\n\n\n-\n\n\n\n"); err != nil || c["cron_table_prefix"] != "" || c["cron_db_password"] != "old-secret" || strings.Contains(output.String(), "secret") {
		t.Fatalf("saved defaults, password reuse or prefix reset failed: %v", err)
	}
	if err := prompt("\nnew.example\n\n\n\n\n\n\n"); err == nil || c["cron_db_tls"] != "yes" {
		t.Fatal("should require password and default to TLS after changing server")
	}
	if err := prompt("no\n"); err != nil || c["cron_metrics"] != "no" || c["cron"] != "yes" || c["mysql_password"] != "exporter-secret" {
		t.Fatalf("disabled unrelated feature: %v", err)
	}
	for key := range c {
		if strings.HasPrefix(key, "cron_db_") || key == "cron_table_prefix" {
			t.Fatalf("disabled reader kept %s", key)
		}
	}
}

func TestCronRetentionConsent(t *testing.T) {
	const pending = `{"format":1,"minimum_minutes":1500,"changes":[{"scope":"default","id":0,"path":"system/cron/default/history_success_lifetime","before":"60","after":"1500"}],"blocked":[],"sufficient":false}`
	const ready = `{"format":1,"minimum_minutes":1500,"changes":[],"blocked":[],"sufficient":true}`
	for _, tc := range []struct {
		name, plan, input        string
		readOnly, apply, success bool
	}{
		{"check", pending, "yes\n", true, false, false},
		{"decline", pending, "\n", false, false, false},
		{"apply", pending, "так\n", false, true, true},
		{"already sufficient", ready, "", false, false, true},
		{"locked", strings.Replace(pending, `"blocked":[]`, `"blocked":[{"scope":"default","id":0,"path":"system/cron/default/history_failure_lifetime"}]`, 1), "yes\n", false, false, false},
		{"unexpected path", strings.Replace(pending, "system/cron", "other", 1), "yes\n", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cronFixture(t, dir, "runuser", `#!/bin/sh
case "$*" in
  *"--action=plan"*) echo "$PLAN" ;;
  *"--action=apply"*) /bin/cat > applied; echo "$AFTER" ;;
  *) exit 2 ;;
esac
`)
			t.Setenv("PATH", dir)
			t.Setenv("PLAN", tc.plan)
			t.Setenv("AFTER", ready)
			c := hostconfig.Settings{"magento_root": dir, "user": "shop", "php_bin": "/usr/bin/php"}
			w := New(dir, dir, dir, c, strings.NewReader(tc.input), io.Discard, io.Discard)
			backup := dir
			if tc.readOnly {
				backup = ""
			}
			if err := w.cronRetention(backup); (err == nil) != tc.success {
				t.Fatalf("unexpected result: %v", err)
			}
			for _, file := range []string{"applied", "cron-retention-before.json"} {
				data, err := os.ReadFile(filepath.Join(dir, file))
				if tc.apply && (err != nil || string(data) != tc.plan+"\n") || !tc.apply && !os.IsNotExist(err) {
					t.Errorf("unexpected receipt %s", file)
				}
			}
		})
	}
}

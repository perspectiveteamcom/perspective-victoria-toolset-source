package wizard

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/provision"
)

const sampleCollector = `{"processors":{"custom":{}},"receivers":{"otlp":{}},"service":{"pipelines":{"traces":{"receivers":["otlp"]}}}}`

func TestCronCollectorConfig(t *testing.T) {
	root, work := t.TempDir(), t.TempDir()
	cronFixture(t, root, "collector.yaml", sampleCollector)
	c := hostconfig.Settings{"agent_root": root, "cron_metrics": "yes", "cron_db_host": "localhost", "cron_db_tcp": "3306", "cron_db_name": "shop", "cron_db_user": "reader", "cron_db_tls": "no", "cron_db_password": "dummy$pw", "cron_table_prefix": "mx_"}
	if err := provision.StageCron(work, c); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(work, "collector.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"sql_query/magento_cron", "metrics/cron", "otlp_http/backend", "resource/project", "transform/metric_resource", "mx_cron_schedule", "magento.cron.sql.history.ready", "${file:" + root + "/cron-db-password}"} {
		if !bytes.Contains(raw, []byte(part)) {
			t.Errorf("missing %s", part)
		}
	}
	password, err := os.ReadFile(filepath.Join(work, "cron-db-password"))
	if err != nil || string(password) != "dummy$$pw" || bytes.Contains(raw, []byte("dummy")) {
		t.Fatal("incorrect password file or inline credentials")
	}
	c["agent_root"], c["cron_metrics"] = work, "no"
	if err := provision.StageCron(root, c); err != nil {
		t.Fatal(err)
	}
	var restored map[string]any
	if err := hostconfig.Read(filepath.Join(root, "collector.yaml"), &restored); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(restored)
	if err != nil || string(b) != sampleCollector {
		t.Fatalf("unrelated config changed: %s", b)
	}
}

func TestInstalledCronTransaction(t *testing.T) {
	const unit = "observability-shop-collector.service"
	for _, tc := range []struct {
		name, fail string
		enable     bool
		restarts   int
	}{
		{"disable", "", false, 1},
		{"validate fails", "validate", false, 0},
		{"restore after failed restart", "restart", false, 2},
		{"probe fails", "probe", true, 0},
		{"enable", "", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The SQL preflight creates a root-owned directory for an unprivileged user.
			if tc.enable && os.Geteuid() != 0 && tc.fail == "" {
				t.Skip("successful probe needs root for chown")
			}
			root, state, work := t.TempDir(), t.TempDir(), t.TempDir()
			c := hostconfig.Settings{"project": "shop", "agent_root": root, "bin_dir": root, "agent_user": "nobody", "state_root": state, "cron_metrics": "no", "finished": "yes"}
			initial := sampleCollector
			if tc.enable {
				c["cron_metrics"] = "yes"
				c["cron_db_host"], c["cron_db_tcp"], c["cron_db_name"] = "localhost", "3306", "shop"
				c["cron_db_user"], c["cron_db_password"], c["cron_db_tls"] = "reader", "new-password", "no"
			} else {
				initial = `{"receivers":{"sql_query/magento_cron":{}},"service":{"pipelines":{"metrics/cron":{}}}}`
			}
			cronFixture(t, root, "collector.yaml", initial)
			cronFixture(t, root, "cron-db-password", "previous")
			cronFixture(t, root, "agent.env", "OBSERVABILITY_NODE=shop\n")
			cronFixture(t, state, "settings.json", "{}")
			cronFixture(t, root, "otelcol-contrib", `#!/bin/sh
[ "$1" = validate ] && [ "$OBSERVABILITY_NODE" = shop ] && [ "$FAIL" != validate ]
`)
			cronFixture(t, root, "systemctl", `#!/bin/sh
echo "$*" >> "$CALLS"
if [ "$1" = restart ] && [ "$FAIL" = restart ] && [ ! -e "$CALLS.failed" ]; then
  echo failed > "$CALLS.failed"
  exit 1
fi
`)
			cronFixture(t, root, "runuser", `#!/bin/sh
[ "$FAIL" != probe ] || exit 1
path=${5#--config=}
echo '{"resourceMetrics":[{"scopeMetrics":[{"metrics":[{"name":"magento.cron.sql.retained.jobs","gauge":{"dataPoints":[{}]}},{"name":"magento.cron.sql.observed","gauge":{"dataPoints":[{}]}},{"name":"magento.cron.sql.heartbeat","gauge":{"dataPoints":[{}]}},{"name":"magento.cron.sql.history.ready","gauge":{"dataPoints":[{}]}},{"name":"magento.cron.sql.history.since","gauge":{"dataPoints":[{}]}}]}]}]}' > "${path%/*}/results/metrics.json"
`)
			calls := filepath.Join(root, "calls")
			t.Setenv("CALLS", calls)
			t.Setenv("PATH", root)
			t.Setenv("FAIL", tc.fail)
			w := New(root, state, work, c, strings.NewReader(""), io.Discard, io.Discard)
			tx, err := newTransaction(state)
			if err != nil {
				t.Fatal(err)
			}
			err = w.installCronMetrics(tx, unit, os.Getegid())
			if (err != nil) != (tc.fail != "") {
				t.Fatalf("install: %v", err)
			}
			events, _ := os.ReadFile(calls)
			if strings.Count(string(events), "restart "+unit+"\n") != tc.restarts {
				t.Fatalf("unexpected restarts: %s", events)
			}
			collector, _ := os.ReadFile(filepath.Join(root, "collector.yaml"))
			secret, readErr := os.ReadFile(filepath.Join(root, "cron-db-password"))
			got, err := hostconfig.Load(filepath.Join(state, "settings.json"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.fail != "" {
				if string(collector) != initial || string(secret) != "previous" || len(got) != 0 {
					t.Fatal("rollback did not restore all files")
				}
				return
			}
			if got["finished"] != "yes" || got["cron_metrics"] != c["cron_metrics"] || bytes.Contains(collector, []byte("metrics/cron")) != tc.enable {
				t.Fatal("wrong activated settings")
			}
			if tc.enable && string(secret) != "new-password" || !tc.enable && !os.IsNotExist(readErr) {
				t.Fatal("wrong active secret")
			}
		})
	}
}

package wizard

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"victoria/observability-agent/internal/hostconfig"
)

func TestStatusSuccessBanner(t *testing.T) {
	const metrics = "otelcol_receiver_accepted_spans_total 1236\notelcol_exporter_sent_spans_total 1130\notelcol_receiver_accepted_log_records 1936\notelcol_exporter_sent_log_records 1936\n"
	for _, test := range []struct {
		name, finished, response, inactive string
		success                            bool
	}{
		{"healthy", "yes", metrics, "", true},
		{"unfinished", "no", metrics, "", false},
		{"inactive unit", "yes", metrics, "observability-demo-vmagent.service", false},
		{"missing metrics", "yes", "", "", false},
		{"no exported spans yet", "yes", strings.Replace(metrics, "1130", "0", 1), "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "systemd"), 0700); err != nil {
				t.Fatal(err)
			}
			systemctl := filepath.Join(root, "systemctl")
			if err := os.WriteFile(systemctl, []byte("#!/bin/sh\n[ \"$1\" != is-active ] || [ \"$3\" != \"$INACTIVE_UNIT\" ]\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", root)
			t.Setenv("INACTIVE_UNIT", test.inactive)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, test.response) }))
			defer server.Close()
			c := hostconfig.Settings{"project": "demo", "agent_root": root, "php_bin": "/bin/true", "finished": test.finished, "features": "otel", "tracing_provider": "otel", "metrics_port": strconv.Itoa(server.Listener.Addr().(*net.TCPAddr).Port)}
			var output bytes.Buffer
			w := New(root, root, root, c, strings.NewReader(""), &output, io.Discard)
			if err := w.status(); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(output.String(), "✅  demo"); got != test.success {
				t.Fatalf("banner=%v, output:\n%s", got, output.String())
			}
		})
	}
}

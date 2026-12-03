package delivery

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSmokeRoundTrip(t *testing.T) {
	t.Setenv("OBSERVABILITY_READ_TOKEN", "read-fixture")
	t.Setenv("OBSERVABILITY_INGEST_TOKEN", "write-fixture")
	seen := make(chan string, 3)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || !json.Valid(b) || r.Method != "POST" || strings.Contains(string(b), "TRACE_ID") {
			t.Error("invalid OTLP upload")
		}
		seen <- r.URL.Path
	}))
	defer collector.Close()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer read-fixture" {
			w.WriteHeader(401)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/traces/select/jaeger/api/traces/"):
			fmt.Fprint(w, strings.TrimPrefix(r.URL.Path, "/traces/select/jaeger/api/traces/"))
		case r.URL.Path == "/logs/select/logsql/query":
			fmt.Fprint(w, r.URL.Query().Get("query"))
		case r.URL.Path == "/metrics/api/v1/query":
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"fixture"},"value":[0,"1"]}]}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer backend.Close()
	if err := Smoke([]string{"--collector", collector.URL, "--backend", backend.URL}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/v1/traces", "/v1/logs", "/v1/metrics"} {
		if got := <-seen; got != want {
			t.Fatalf("received %s, want %s", got, want)
		}
	}
}

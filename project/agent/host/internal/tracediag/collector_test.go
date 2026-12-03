package tracediag

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCounterDeltas(t *testing.T) {
	var n atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		i := n.Add(1)
		fmt.Fprintf(w, "otelcol_receiver_accepted_spans{receiver=\"otlp\"} %d\notelcol_exporter_sent_spans %d\notelcol_exporter_queue_size %d\nother_secret_metric 1\n", i, 4-i, i)
		if i == 2 {
			fmt.Fprintln(w, "otelcol_exporter_send_failed_spans 0")
		}
	}))
	defer endpoint.Close()
	result := map[string]any{}
	if !collect(result, endpoint.Listener.Addr().(*net.TCPAddr).Port, time.Millisecond) {
		t.Fatal(result)
	}
	deltas := result["counter_deltas"].(map[string]float64)
	if len(deltas) != 2 || deltas[`otelcol_receiver_accepted_spans{receiver="otlp"}`] != 1 || deltas["otelcol_exporter_sent_spans"] != -1 {
		t.Fatal(deltas)
	}
	if len(result["counter_resets"].([]string)) != 1 || len(result["new_series"].([]string)) != 1 {
		t.Fatal(result)
	}
}

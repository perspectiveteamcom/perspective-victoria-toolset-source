package tracediag

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var metric = regexp.MustCompile(`^otelcol_(?:receiver_(?:accepted|refused)_spans|exporter_(?:sent|send_failed|enqueue_failed)_spans|exporter_queue_(?:size|capacity)|processor_(?:incoming_items|outgoing_items|probabilistic_sampler_count_traces_sampled))(?:\{|\s)`)

func snapshot(client *http.Client, port int) (map[string]float64, error) {
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/metrics", port))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	const limit = 4 << 20
	scan := bufio.NewScanner(io.LimitReader(resp.Body, limit))
	scan.Buffer(make([]byte, 4096), limit)
	values := map[string]float64{}
	for scan.Scan() {
		line := scan.Text()
		if !metric.MatchString(line) {
			continue
		}
		i := strings.LastIndexByte(line, ' ')
		if i < 0 {
			return nil, errors.New("malformed metric")
		}
		n, err := strconv.ParseFloat(line[i+1:], 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, errors.New("invalid metric value")
		}
		values[line[:i]] = n
	}
	return values, scan.Err()
}
func collect(result map[string]any, port int, interval time.Duration) bool {
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	first, err := snapshot(client, port)
	start := time.Now()
	var last map[string]float64
	if err == nil {
		time.Sleep(interval)
		last, err = snapshot(client, port)
	}
	if err != nil {
		result["issues"] = []map[string]string{{"collector_endpoint_unavailable": err.Error()}}
		return false
	}
	result["interval_seconds"] = math.Round(time.Since(start).Seconds()*1000) / 1000
	deltas := map[string]float64{}
	resets := []string{}
	fresh := []string{}
	for name, value := range last {
		before, ok := first[name]
		if !ok {
			fresh = append(fresh, name)
			continue
		}
		if strings.Contains(name, "queue_") {
			continue
		}
		deltas[name] = value - before
		if deltas[name] < 0 {
			resets = append(resets, name)
		}
	}
	sort.Strings(resets)
	sort.Strings(fresh)
	result["collector_after"] = last
	result["counter_deltas"] = deltas
	result["counter_resets"] = resets
	result["new_series"] = fresh
	result["meaning"] = "Generate ordinary shop traffic during this interval. Counters measure transport; they do not prove call coverage. Empty deltas may mean no traffic or no instrumentation."
	return true
}

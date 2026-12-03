package delivery

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

//go:embed smoke/*.json
var smokeSignals embed.FS

func Smoke(args []string) error {
	flags := flag.NewFlagSet("smoke", flag.ContinueOnError)
	collector := flags.String("collector", "", "local Collector HTTP origin")
	backend := flags.String("backend", "", "tenant read origin")
	if err := flags.Parse(args); err != nil {
		return err
	}
	token := os.Getenv("OBSERVABILITY_READ_TOKEN")
	ingest := os.Getenv("OBSERVABILITY_INGEST_TOKEN")
	read, err := newClient(*backend, token, false)
	if err != nil {
		return err
	}
	if ingest == "" || *collector == "" {
		return errors.New("provide --collector and OBSERVABILITY_INGEST_TOKEN")
	}
	b := make([]byte, 24)
	if _, err = rand.Read(b); err != nil {
		return err
	}
	trace, span := hex.EncodeToString(b[:16]), hex.EncodeToString(b[16:])
	marker := "observability-smoke-" + trace
	now := time.Now()
	vars := strings.NewReplacer("TRACE_ID", trace, "SPAN_ID", span, "MARKER", marker, "START_NANO", strconv.FormatInt(now.UnixNano(), 10), "END_NANO", strconv.FormatInt(now.Add(time.Millisecond).UnixNano(), 10))
	for _, signal := range []string{"traces", "logs", "metrics"} {
		text, e := smokeSignals.ReadFile("smoke/" + signal + ".json")
		if e != nil {
			return e
		}
		req, e := http.NewRequest("POST", strings.TrimRight(*collector, "/")+"/v1/"+signal, strings.NewReader(vars.Replace(string(text))))
		if e != nil {
			return e
		}
		req.Header.Set("Content-Type", "application/json")
		r, e := read.http.Do(req)
		if e != nil {
			return e
		}
		r.Body.Close()
		if r.StatusCode/100 != 2 {
			return fmt.Errorf("Collector HTTP %d for %s", r.StatusCode, signal)
		}
	}
	for _, test := range []struct {
		name, path, marker string
		q                  url.Values
	}{{"trace", "/traces/select/jaeger/api/traces/" + trace, trace, nil}, {"log", "/logs/select/logsql/query", marker, url.Values{"query": {marker}, "limit": {"1"}}}, {"metric", "/metrics/api/v1/query", "", url.Values{"query": {"observability_smoke_number_" + trace}}}} {
		if err = smokeRead(read, test.name, test.path, test.marker, test.q); err != nil {
			return err
		}
	}
	for _, credential := range []string{"", ingest} {
		req, e := http.NewRequest("GET", read.endpoint+"/metrics/api/v1/query?query=up", nil)
		if e != nil {
			return e
		}
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		r, e := read.http.Do(req)
		if e != nil {
			return e
		}
		r.Body.Close()
		if r.StatusCode != 400 && r.StatusCode != 401 && r.StatusCode != 403 {
			return fmt.Errorf("unexpected response to unauthorized read: HTTP %d", r.StatusCode)
		}
	}
	rows, err := read.metrics("up", time.Now().Unix())
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return errors.New("no scrape targets")
	}
	for _, row := range rows {
		v, e := strconv.ParseFloat(fmt.Sprint(row.Value[1]), 64)
		if e != nil || v != 1 {
			return errors.New("a scrape target is down")
		}
	}
	return json.NewEncoder(os.Stdout).Encode(object{"trace_id": trace, "marker": marker, "targets": len(rows)})
}
func smokeRead(c client, name, path, marker string, q url.Values) error {
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		u := c.endpoint + path
		if len(q) > 0 {
			u += "?" + q.Encode()
		}
		req, err := http.NewRequest("GET", u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		r, err := c.http.Do(req)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, responseLimit+1))
		r.Body.Close()
		if err != nil {
			return err
		}
		if len(b) > responseLimit {
			return errors.New("oversized readback")
		}
		switch r.StatusCode {
		case 404, 503:
		case 200:
			if bytes.Contains(b, []byte("DO_NOT_EXPORT")) || bytes.Contains(b, []byte("person@example.invalid")) {
				return fmt.Errorf("%s privacy filtering failed", name)
			}
			if marker != "" && bytes.Contains(b, []byte(marker)) {
				return nil
			}
			if name == "metric" {
				var v struct {
					Data struct{ Result []json.RawMessage }
				}
				if err = json.Unmarshal(b, &v); err != nil {
					return err
				}
				if len(v.Data.Result) > 0 {
					return nil
				}
			}
		default:
			return fmt.Errorf("%s readback HTTP %d", name, r.StatusCode)
		}
		time.Sleep(2 * time.Second)
	}
	return errors.New(name + " readback timed out")
}

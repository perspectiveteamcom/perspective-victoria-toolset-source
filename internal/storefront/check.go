// Package storefront checks propagation of a known remote parent through a selected shop.
package storefront

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"victoria/internal/configfile"
)

type config struct {
	Origin, Project, Environment, TracesURL, ReadToken string
	Paths                                              map[string]string
	HTTPCredentials                                    struct{ Username, Password string }
}
type probe struct {
	name, path string
	status     int
	graphql    bool
}

func client(origin *url.URL, timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(req *http.Request, from []*http.Request) error {
		if req.URL.Scheme != origin.Scheme || req.URL.Host != origin.Host || len(from) >= 10 {
			return errors.New("refused redirect outside the configured origin or redirect limit")
		}
		return nil
	}}
}
func Run(args []string) (err error) {
	flags := flag.NewFlagSet("check-storefront-traces", flag.ContinueOnError)
	input := flags.String("config", "", "private JSON config")
	output := flags.String("output", "", "report path")
	if err = flags.Parse(args); err != nil {
		return err
	}
	if *input == "" || *output == "" || flags.NArg() != 0 {
		return errors.New("provide --config FILE and --output FILE")
	}
	b, err := os.ReadFile(*input)
	if err != nil {
		return err
	}
	var c config
	if err = json.Unmarshal(b, &c); err != nil {
		return err
	}
	origin, err := url.Parse(c.Origin)
	if err != nil || origin.Scheme != "https" || origin.Host == "" || origin.User != nil {
		return errors.New("expected HTTPS storefront origin")
	}
	backend, err := url.Parse(c.TracesURL)
	if err != nil || backend.Host == "" || backend.User != nil || !(backend.Scheme == "https" || backend.Scheme == "http" && (backend.Hostname() == "localhost" || backend.Hostname() == "127.0.0.1")) {
		return errors.New("invalid trace backend URL")
	}
	names := []string{}
	for k := range c.Paths {
		names = append(names, k)
	}
	sort.Strings(names)
	cases := []probe{}
	for _, n := range names {
		cases = append(cases, probe{n, c.Paths[n], 200, false})
	}
	cases = append(cases, probe{"rest-success", "/rest/V1/directory/countries/NL", 200, false}, probe{"rest-not-found", "/rest/V1/directory/countries/ZZZZ", 404, false}, probe{"graphql-store", "/graphql", 200, true})
	ids, err := sampled(len(cases))
	if err != nil {
		return err
	}
	rows := []object{}
	report := object{"project": c.Project, "environment": c.Environment, "recorded_at": time.Now().UTC().Format(time.RFC3339), "vps_settings_changed": false, "sampling_selection": object{"collector_seed_assumed_from_generator": 17161, "local_sampling_percentage": 0.1}}
	defer func() {
		report["requests"] = rows
		report["status"] = "passed"
		if err != nil {
			report["status"] = "failed"
			report["error"] = err.Error()
		}
		b, e := json.MarshalIndent(report, "", "  ")
		if e == nil {
			e = configfile.Write(*output, append(b, '\n'), 0600)
		}
		err = errors.Join(err, e)
	}()
	for i, p := range cases {
		parent, e := randomID(8)
		if e != nil {
			return e
		}
		r := object{"name": p.name, "path": p.path, "trace_id": ids[i], "remote_parent_id": parent}
		rows = append(rows, r)
		if err = send(c, origin, p, r, ids[i], parent); err != nil {
			return err
		}
		if err = checkTrace(c, backend, r, ids[i], parent); err != nil {
			return err
		}
		if err = json.NewEncoder(os.Stdout).Encode(r); err != nil {
			return err
		}
	}
	return nil
}
func send(c config, origin *url.URL, p probe, r object, tid, parent string) error {
	u, err := origin.Parse(p.path)
	if err != nil || u.Host != origin.Host || u.Scheme != origin.Scheme || u.User != nil {
		return errors.New("invalid storefront request path")
	}
	method := "GET"
	var body io.Reader
	if p.graphql {
		method = "POST"
		body = bytes.NewBufferString(`{"query":"query AcceptanceStore { storeConfig { store_code } }"}`)
	} else {
		k, e := randomID(8)
		if e != nil {
			return e
		}
		q := u.Query()
		q.Set("observability_acceptance", k)
		u.RawQuery = q.Encode()
	}
	req, err := http.NewRequest(method, u.String(), body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.HTTPCredentials.Username, c.HTTPCredentials.Password)
	req.Header.Set("traceparent", "00-"+tid+"-"+parent+"-01")
	req.Header.Set("Cache-Control", "no-cache")
	if p.graphql {
		req.Header.Set("Content-Type", "application/json")
	}
	start := time.Now()
	resp, err := client(origin, time.Minute).Do(req)
	if err != nil {
		return errors.New("storefront request failed: " + p.name)
	}
	defer resp.Body.Close()
	if p.graphql {
		var v struct {
			Errors []any
			Data   struct {
				StoreConfig struct {
					Code string `json:"store_code"`
				}
			}
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&v) != nil || len(v.Errors) > 0 || v.Data.StoreConfig.Code == "" {
			return errors.New("unexpected GraphQL response")
		}
	} else if _, err = io.Copy(io.Discard, resp.Body); err != nil {
		return err
	}
	cache := map[string]string{}
	for _, k := range []string{"X-Magento-Cache-Debug", "X-Cache", "Age"} {
		if v := resp.Header.Get(k); v != "" {
			cache[k] = v
		}
	}
	r["status"], r["duration_seconds"], r["cache_headers"] = resp.StatusCode, time.Since(start).Seconds(), cache
	if resp.StatusCode != p.status {
		return fmt.Errorf("%s returned HTTP %d", p.name, resp.StatusCode)
	}
	return nil
}

type span struct {
	TraceID, SpanID, OperationName string
	References                     []struct{ RefType, SpanID string }
}

func checkTrace(c config, origin *url.URL, r object, tid, parent string) error {
	httpClient := client(origin, 10*time.Second)
	var spans []span
	last := ""
	stable := 0
	for end := time.Now().Add(time.Minute); time.Now().Before(end); {
		req, err := http.NewRequest("GET", strings.TrimRight(c.TracesURL, "/")+"/api/traces/"+tid, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.ReadToken)
		resp, err := httpClient.Do(req)
		if err != nil {
			return errors.New("trace storage unavailable")
		}
		if resp.StatusCode == 200 {
			var v struct{ Data []struct{ Spans []span } }
			err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&v)
			if err == nil && len(v.Data) > 0 {
				spans = v.Data[0].Spans
			}
		} else if resp.StatusCode != 404 {
			err = fmt.Errorf("trace storage HTTP %d", resp.StatusCode)
		}
		resp.Body.Close()
		if err != nil {
			return err
		}
		ids := []string{}
		for _, s := range spans {
			ids = append(ids, s.SpanID)
		}
		sort.Strings(ids)
		signature := strings.Join(ids, ",")
		if signature != "" && signature == last {
			stable++
		} else {
			stable = 0
		}
		last = signature
		if stable >= 3 {
			break
		}
		time.Sleep(time.Second)
	}
	if len(spans) == 0 {
		return errors.New("trace missing for " + fmt.Sprint(r["name"]))
	}
	ids := map[string]bool{}
	for _, s := range spans {
		ids[s.SpanID] = true
	}
	roots, missing := 0, 0
	types := map[string]int{"pdo": 0, "redis": 0, "magento": 0}
	for _, s := range spans {
		if s.TraceID != tid {
			return errors.New("storage returned another trace ID")
		}
		root := false
		for _, ref := range s.References {
			if ref.RefType != "CHILD_OF" {
				continue
			}
			if ref.SpanID == parent {
				root = true
			} else if !ids[ref.SpanID] {
				missing++
			}
		}
		if root {
			roots++
		}
		for k := range types {
			if strings.Contains(strings.ToLower(s.OperationName), k) {
				types[k]++
			}
		}
	}
	r["spans"], r["roots_with_expected_remote_parent"], r["missing_internal_parents"], r["storage_stable_polls"] = len(spans), roots, missing, stable
	for k, v := range types {
		r[k+"_spans"] = v
	}
	if roots != 1 || missing != 0 {
		return errors.New("unexpected remote parent or missing internal parent")
	}
	return nil
}

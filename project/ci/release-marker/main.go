// Command release-marker records a deployment event through the private project Collector.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type marker struct {
	endpoint, service, version, status, id string
	verification                           bool
}
type fields map[string]any

var safe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,127}$`)

func parse(args []string) (marker, error) {
	var m marker
	f := flag.NewFlagSet("release-marker", flag.ContinueOnError)
	f.StringVar(&m.endpoint, "endpoint", "http://127.0.0.1:4318", "private project Collector origin")
	f.StringVar(&m.service, "service", "magento-deployment", "OTLP service name")
	f.StringVar(&m.version, "version", "", "release tag, commit or build ID")
	f.StringVar(&m.status, "status", "", "started, succeeded, failed or rolled_back")
	f.StringVar(&m.id, "event-id", "", "optional CI event ID")
	f.BoolVar(&m.verification, "verification", false, "mark an explicit test event")
	if err := f.Parse(args); err != nil {
		return m, err
	}
	if f.NArg() != 0 || !safe.MatchString(m.service) || !safe.MatchString(m.version) || !slices.Contains([]string{"started", "succeeded", "failed", "rolled_back"}, m.status) {
		return m, errors.New("provide a valid --version, --service and --status")
	}
	present := false
	f.Visit(func(v *flag.Flag) {
		if v.Name == "event-id" {
			present = true
		}
	})
	if present && !safe.MatchString(m.id) {
		return m, errors.New("invalid event ID")
	}
	u, err := url.Parse(m.endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return m, errors.New("endpoint must be a Collector origin without credentials, query or path")
	}
	if m.id == "" {
		var id [16]byte
		if _, err = rand.Read(id[:]); err != nil {
			return m, err
		}
		id[6] = (id[6] & 0x0f) | 0x40
		id[8] = (id[8] & 0x3f) | 0x80
		m.id = fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	}
	return m, nil
}
func attr(key, value string) fields { return fields{"key": key, "value": fields{"stringValue": value}} }
func (m marker) payload() fields {
	body := "Deployment " + m.status + ": " + m.version
	if m.verification {
		body = "[verification] " + body
	}
	severity := 9
	if m.status == "failed" {
		severity = 17
	}
	record := fields{"timeUnixNano": strconv.FormatInt(time.Now().UnixNano(), 10), "severityNumber": severity, "body": fields{"stringValue": body}, "attributes": []fields{attr("event.name", "deployment"), attr("deployment.version", m.version), attr("deployment.status", m.status), attr("deployment.event_id", m.id), attr("deployment.verification", strconv.FormatBool(m.verification))}}
	return fields{"resourceLogs": []fields{{"resource": fields{"attributes": []fields{attr("service.name", m.service)}}, "scopeLogs": []fields{{"scope": fields{"name": "company.deployment", "version": "0.1.0"}, "logRecords": []fields{record}}}}}}
}
func (m marker) send() error {
	data, err := json.Marshal(m.payload())
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Post(strings.TrimRight(m.endpoint, "/")+"/v1/logs", "application/json", bytes.NewReader(data))
	if err != nil {
		return errors.New("deployment marker delivery failed: transport error")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("deployment marker delivery failed: HTTP %d", resp.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, 1024*1024+1))
	if err != nil || len(data) > 1024*1024 {
		return errors.New("invalid Collector response")
	}
	if len(data) == 0 {
		return nil
	}
	var result struct {
		PartialSuccess struct {
			Rejected json.RawMessage `json:"rejectedLogRecords"`
		}
	}
	if err = json.Unmarshal(data, &result); err != nil {
		return errors.New("invalid Collector response")
	}
	if raw := result.PartialSuccess.Rejected; raw != nil {
		rejected, err := strconv.ParseInt(strings.Trim(string(raw), "\""), 10, 64)
		if err != nil || rejected != 0 {
			return errors.New("Collector rejected the deployment event")
		}
	}
	return nil
}
func main() {
	m, err := parse(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err = m.send(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err = json.NewEncoder(os.Stdout).Encode(fields{"event_id": m.id, "version": m.version, "status": m.status, "verification": m.verification, "collector_accepted": true}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

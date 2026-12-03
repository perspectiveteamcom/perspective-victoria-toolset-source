package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

type exporter struct {
	queue           *queue
	client          *http.Client
	endpoint, token string
}

func (e *exporter) send(ctx context.Context, row entry) string {
	req, err := http.NewRequestWithContext(ctx, "POST", e.endpoint+"/ingest?"+row.query, bytes.NewReader(row.body))
	if err != nil {
		return "invalid backend"
	}
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Authorization", "Bearer "+e.token)
	req.Header.Set("User-Agent", "observability-profile-gateway/1.0")
	res, err := e.client.Do(req)
	if err != nil {
		return "backend unavailable"
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Sprintf("HTTP %d", res.StatusCode)
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(res.Body, 4096)); err != nil {
		return "backend read error"
	}
	if _, err := e.queue.Exec("DELETE FROM queue WHERE id=?", row.id); err != nil {
		return "queue delete error"
	}
	return ""
}
func (e *exporter) run(ctx context.Context) {
	last := ""
	var reported time.Time
	for ctx.Err() == nil {
		row, err := e.queue.next()
		reason := ""
		switch {
		case err == nil:
			reason = e.send(ctx, row)
			if reason == "" {
				if last != "" {
					fmt.Fprintln(os.Stderr, "Profile export resumed; queue is draining.")
					last = ""
				}
				continue
			}
		case !errors.Is(err, sql.ErrNoRows):
			reason = "queue read error"
		}
		if reason != "" && ctx.Err() == nil && (reason != last || time.Since(reported) >= time.Minute) {
			fmt.Fprintf(os.Stderr, "Profile export failed: %s; retrying queued profile.\n", reason)
			last = reason
			reported = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

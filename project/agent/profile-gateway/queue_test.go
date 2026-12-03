package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFailedExportSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	q, err := openQueue(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = q.push("name=fixture", []byte("main;sample 1")); err != nil {
		t.Fatal(err)
	}
	code := 403
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Query().Get("name") != "fixture" {
			t.Error("export identity changed")
		}
		w.WriteHeader(code)
	}))
	defer server.Close()
	send := func(q *queue) string {
		t.Helper()
		row, err := q.next()
		if err != nil {
			t.Fatal(err)
		}
		e := exporter{q, server.Client(), server.URL, "fixture"}
		return e.send(context.Background(), row)
	}
	if reason := send(q); reason != "HTTP 403" {
		t.Fatal(reason)
	}
	if err = q.Close(); err != nil {
		t.Fatal(err)
	}
	q, err = openQueue(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	code = 202
	if reason := send(q); reason != "" {
		t.Fatal(reason)
	}
	if _, err = q.next(); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("acknowledged row still queued: %v", err)
	}
}

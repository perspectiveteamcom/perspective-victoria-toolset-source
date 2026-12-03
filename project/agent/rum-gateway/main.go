package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

type gateway struct {
	origins            []string
	collector, service string
	client             *http.Client
	slots              chan struct{}
}

func (g *gateway) export(signal string, b *batch) error {
	data, err := json.Marshal(b.payload(signal))
	if err != nil {
		return err
	}
	res, err := g.client.Post(g.collector+"/v1/"+signal, "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errors.New("export failed")
	}
	_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	return err
}
func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", "0")
	if r.Method == "GET" {
		if r.URL.RequestURI() == "/healthz" {
			w.WriteHeader(200)
		} else {
			w.WriteHeader(405)
		}
		return
	}
	if r.Method != "POST" {
		w.WriteHeader(501)
		return
	}
	if r.URL.RequestURI() != "/v1/browser" {
		w.WriteHeader(404)
		return
	}
	origin := r.Header.Get("Origin")
	if origin == "" || !slices.Contains(g.origins, origin) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		w.WriteHeader(403)
		return
	}
	mime, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if strings.TrimSpace(mime) != "application/json" {
		w.WriteHeader(415)
		return
	}
	if r.ContentLength <= 0 || r.ContentLength > 4096 {
		w.WriteHeader(413)
		return
	}
	select {
	case g.slots <- struct{}{}:
		defer func() { <-g.slots }()
	default:
		w.WriteHeader(429)
		return
	}
	b, err := parse(http.MaxBytesReader(w, r.Body, 4096), g.service)
	if err != nil {
		w.WriteHeader(400)
		return
	}
	if g.export("metrics", b) != nil || len(b.records) > 0 && g.export("logs", b) != nil {
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(202)
}
func env(key, fallback string) string {
	if v, present := os.LookupEnv(key); present {
		return v
	}
	return fallback
}
func main() {
	origins, ok := os.LookupEnv("RUM_ALLOWED_ORIGINS")
	if !ok {
		fmt.Fprintln(os.Stderr, "RUM_ALLOWED_ORIGINS is required")
		os.Exit(1)
	}
	g := &gateway{strings.Split(origins, ","), strings.TrimRight(env("COLLECTOR_ENDPOINT", "http://observability-collector:4318"), "/"), env("RUM_SERVICE_NAME", "magento-browser"), &http.Client{Timeout: 500 * time.Millisecond}, make(chan struct{}, 16)}
	server := http.Server{Addr: net.JoinHostPort(env("GATEWAY_LISTEN_HOST", "0.0.0.0"), env("GATEWAY_LISTEN_PORT", "8080")), Handler: g, ReadTimeout: 2 * time.Second, IdleTimeout: 2 * time.Second, MaxHeaderBytes: 1 << 16}
	if err := server.ListenAndServe(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

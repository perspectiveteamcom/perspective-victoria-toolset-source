package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const maxBody = 512 * 1024

type gateway struct {
	queue  *queue
	labels project
	slots  chan struct{}
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.RequestURI()
	if r.Method == "GET" && path == "/metrics" {
		count, size, age, err := g.queue.stats()
		if err != nil {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		for _, v := range []struct {
			name  string
			value any
		}{{"profiles", count}, {"bytes", size}, {"oldest_age_seconds", age},
			{"profiles_limit", queueProfilesLimit}, {"bytes_limit", queueBytesLimit}} {
			fmt.Fprintf(w, "# TYPE profile_gateway_queue_%s gauge\nprofile_gateway_queue_%s %v\n", v.name, v.name, v.value)
		}
		return
	}
	w.Header().Set("Content-Length", "0")
	if r.Method == "GET" {
		if path == "/healthz" {
			w.WriteHeader(200)
		} else {
			w.WriteHeader(404)
		}
		return
	}
	if r.Method != "POST" {
		w.WriteHeader(501)
		return
	}
	if path != "/v1/profiles" {
		w.WriteHeader(404)
		return
	}
	if r.Header.Get("Content-Type") != "application/json" {
		w.WriteHeader(415)
		return
	}
	if r.ContentLength < 1 || r.ContentLength > maxBody {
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
	query, body, err := validate(http.MaxBytesReader(w, r.Body, maxBody), g.labels, time.Now())
	if err != nil {
		w.WriteHeader(400)
		return
	}
	if err = g.queue.push(query, body); err != nil {
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(202)
}
func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}
func serve() error {
	for _, key := range []string{"PROFILE_BACKEND", "INGEST_TOKEN", "PROFILE_SERVICE_NAME", "PROFILE_PROJECT", "PROFILE_ENVIRONMENT"} {
		if os.Getenv(key) == "" {
			return fmt.Errorf("%s is required", key)
		}
	}
	port, err := strconv.ParseUint(env("GATEWAY_LISTEN_PORT", "8080"), 10, 16)
	if err != nil {
		return errors.New("invalid listen port")
	}
	q, err := openQueue(env("PROFILE_QUEUE_DIR", "/data"))
	if err != nil {
		return err
	}
	defer q.Close()
	labels := project{os.Getenv("PROFILE_SERVICE_NAME"), os.Getenv("PROFILE_PROJECT"), os.Getenv("PROFILE_ENVIRONMENT")}
	server := http.Server{Addr: net.JoinHostPort(env("GATEWAY_LISTEN_HOST", "0.0.0.0"), strconv.FormatUint(port, 10)), ReadTimeout: 2 * time.Second, IdleTimeout: 2 * time.Second, Handler: &gateway{q, labels, make(chan struct{}, 16)}}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	e := exporter{q, client, strings.TrimRight(os.Getenv("PROFILE_BACKEND"), "/"), os.Getenv("INGEST_TOKEN")}
	done := make(chan struct{})
	go func() { defer close(done); e.run(ctx) }()
	go func() {
		<-ctx.Done()
		drain, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = server.Shutdown(drain)
	}()
	err = server.Serve(listener)
	cancel()
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
func main() {
	if err := serve(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

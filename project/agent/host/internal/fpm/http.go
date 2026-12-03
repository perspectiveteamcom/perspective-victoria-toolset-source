package fpm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

func Timeout(c hostconfig.Settings, ready bool) (time.Duration, error) {
	k, def := "fpm_smoke_timeout", "5"
	if ready {
		k, def = "fpm_smoke_ready_timeout", "30"
	}
	v, ok := c[k]
	if !ok {
		v = def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 120 || !regexp.MustCompile("^[0-9]{1,3}$").MatchString(v) {
		return 0, errors.New(k + " must be an integer from 1 to 120 seconds")
	}
	return time.Duration(n) * time.Second, nil
}

type transient struct{ error }

func smoke(c hostconfig.Settings, timeout time.Duration, log io.Writer) error {
	u, err := url.Parse(c["fpm_smoke_url"])
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || u.Port() == "" || u.Fragment != "" {
		return errors.New("FPM smoke URL must use an explicit HTTP loopback port")
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil || p < 1 || p > 65535 {
		return errors.New("invalid HTTP loopback port")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(i httptrace.WroteRequestInfo) {
		if i.Err == nil {
			sent.Store(true)
		}
	}})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return errors.New("invalid loopback smoke URL")
	}
	req.Host = c["hostname"]
	req.Header.Set("Cache-Control", "no-cache")
	req.Close = true
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	start := time.Now()
	status := "not received"
	phase := "connecting/sending request"
	r, err := client.Do(req)
	if sent.Load() {
		phase = "waiting for response headers"
	}
	if err == nil {
		defer r.Body.Close()
		status = strconv.Itoa(r.StatusCode)
		if r.StatusCode != 200 {
			failure := fmt.Errorf("FPM HTTP smoke check returned %d (expected 200)", r.StatusCode)
			if r.StatusCode == 502 || r.StatusCode == 503 || r.StatusCode == 504 {
				return transient{failure}
			}
			return failure
		}
		phase = "reading response body"
		_, err = io.Copy(io.Discard, io.LimitReader(r.Body, 65536))
	}
	if err != nil || ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return transient{fmt.Errorf("FPM HTTP smoke check timed out %s after %.1fs (attempt limit %gs; HTTP status %s)", phase, time.Since(start).Seconds(), timeout.Seconds(), status)}
		}
		var network *net.OpError
		msg := errors.New("FPM HTTP smoke check failed " + phase)
		if errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
			return transient{msg}
		}
		return msg
	}
	fmt.Fprintf(log, "Nginx application HTTP smoke: 200 (%.2fs)\n", time.Since(start).Seconds())
	return nil
}
func checkHTTP(c hostconfig.Settings, after bool, log io.Writer) error {
	timeout, err := Timeout(c, false)
	if err != nil {
		return err
	}
	if !after {
		return smoke(c, timeout, log)
	}
	budget, err := Timeout(c, true)
	if err != nil {
		return err
	}
	start := time.Now()
	deadline := start.Add(budget)
	for attempt := 1; ; attempt++ {
		err = smoke(c, min(timeout, time.Until(deadline)), log)
		var retry transient
		if !errors.As(err, &retry) {
			return err
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return fmt.Errorf("FPM HTTP readiness after Nginx reload failed after %d attempts in %.1fs: %w", attempt, time.Since(start).Seconds(), err)
		}
		fmt.Fprintf(log, "FPM HTTP readiness after Nginx reload: attempt %d failed; %.1fs remain: %v\n", attempt, remain.Seconds(), err)
		time.Sleep(min(250*time.Millisecond, remain))
	}
}

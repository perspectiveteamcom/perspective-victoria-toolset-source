package fpm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"victoria/observability-agent/internal/hostconfig"
)

var arities = map[string][2]int{
	"fpm-worker-check": {3, 3}, "fpm-pool-check": {3, 3}, "fpm-user": {2, 2}, "fpm-status": {2, 2}, "fpm": {3, 3},
	"otel-fpm-override": {3, 3}, "otel-isolated-fpm-plan": {3, 3}, "isolated-http-check": {1, 2}, "fpm-exporter-target": {2, 2},
	"prepare-trace-refresh": {3, 3}, "isolated-active-service": {1, 1}, "isolated-rollback-check": {1, 1},
}

func Run(args []string, out, log io.Writer) error {
	if len(args) < 2 {
		return errors.New("provide FPM operation and settings path")
	}
	action, args := args[0], args[1:]
	sizes, ok := arities[action]
	if !ok || len(args) < sizes[0] || len(args) > sizes[1] {
		return errors.New("invalid arguments for " + action)
	}
	c, err := hostconfig.Load(args[0])
	if err != nil {
		return err
	}
	switch action {
	case "prepare-trace-refresh":
		return refresh(c, args[1], args[2])
	case "isolated-http-check":
		if len(args) == 2 && args[1] != "--after-reload" {
			return errors.New("use --after-reload for readiness retries")
		}
		return checkHTTP(c, len(args) == 2, log)
	case "fpm-status", "fpm":
		agent, dest := "", args[1]
		if action == "fpm" {
			agent, dest = args[1], args[2]
		}
		content, err := fragment(c, agent)
		if err != nil {
			return err
		}
		return hostconfig.Write(dest, []byte(content), 0644)
	case "otel-isolated-fpm-plan":
		p, err := isolated(c, args[1], args[2])
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(p)
	case "isolated-rollback-check", "isolated-active-service":
		r, err := Inspect(c, nil)
		if err != nil {
			return err
		}
		if action == "isolated-active-service" {
			if r != nil {
				fmt.Fprintln(out, r.Service)
			}
			return nil
		}
		if r == nil {
			return errors.New("previous isolated service receipt is missing")
		}
		return nil
	case "fpm-exporter-target":
		env, err := hostconfig.EnvironmentFile(filepath.Join(c["agent_root"], "exporters/exporters.env"))
		if err != nil {
			return err
		}
		env.Set("PHP_FPM_SCRAPE_URI", hostconfig.Quoted("tcp://"+c["fpm_status_address"]+"/fpm-status"))
		return hostconfig.Write(args[1], []byte(env.String()), 0640)
	}
	raw, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	text := string(raw)
	switch action {
	case "fpm-user":
		user := Pools(text, false)[c["fpm_pool"]]["user"]
		if user == "" || user == "undefined" {
			return errors.New("FPM pool user is not configured")
		}
		_, err = fmt.Fprintln(out, user)
		return err
	case "fpm-worker-check":
		return workerCheck(c, text, args[2], out)
	case "fpm-pool-check":
		return poolCheck(c, text, args[2] == "telemetry", out)
	case "otel-fpm-override":
		s, err := override(c, text, c["fpm_config"])
		if err != nil {
			return err
		}
		return hostconfig.Write(args[2], []byte(s), 0644)
	}
	return errors.New("unknown FPM operation")
}

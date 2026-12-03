package rabbitmq

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/metricsources"
)

type settings = hostconfig.Settings
type snapshot struct {
	Identity    []string         `json:"identity"`
	Config      []string         `json:"config_files"`
	PluginsFile string           `json:"plugins_file"`
	Enabled     bool             `json:"enabled"`
	Plugins     []string         `json:"active_plugins"`
	Listeners   []map[string]any `json:"listeners"`
}
type status struct {
	PID         json.Number      `json:"pid"`
	Config      []string         `json:"config_files"`
	PluginsFile string           `json:"enabled_plugin_file"`
	Plugins     []string         `json:"active_plugins"`
	Listeners   []map[string]any `json:"listeners"`
	Alarms      []any            `json:"alarms"`
	Maintenance bool             `json:"is_under_maintenance"`
}

func output(timeout time.Duration, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	b, err := exec.CommandContext(ctx, program, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("%s failed: %w; check the local broker, CLI cookie and service configuration", filepath.Base(program), err)
	}
	return b, nil
}
func command(c settings, program string, out any, args ...string) error {
	path := filepath.Join(filepath.Dir(c["rabbitmq_ctl"]), program)
	b, err := output(45*time.Second, path, append([]string{"-q"}, args...)...)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
func mainPID(c settings) (string, error) {
	b, err := output(15*time.Second, "systemctl", "show", c["rabbitmq_service"], "--property=MainPID", "--value")
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	p, err := strconv.Atoi(s)
	if err != nil || p < 0 || strconv.Itoa(p) != s {
		return "", errors.New("cannot establish selected RabbitMQ service state")
	}
	return s, nil
}
func brokerStatus(c settings) (status, error) {
	var s status
	err := command(c, "rabbitmq-diagnostics", &s, "status", "--formatter=json")
	slices.Sort(s.Plugins)
	return s, err
}
func standalone(c settings) error {
	var cluster struct {
		Running []string            `json:"running_nodes"`
		Disk    []string            `json:"disk_nodes"`
		RAM     []string            `json:"ram_nodes"`
		Nodes   map[string][]string `json:"nodes"`
	}
	if err := command(c, "rabbitmq-diagnostics", &cluster, "cluster_status", "--formatter=json"); err != nil {
		return err
	}
	nodes := map[string]bool{}
	for _, list := range append([][]string{cluster.Disk, cluster.RAM}, cluster.Running) {
		for _, name := range list {
			nodes[name] = true
		}
	}
	for _, list := range cluster.Nodes {
		for _, name := range list {
			nodes[name] = true
		}
	}
	if len(nodes) != 1 {
		return errors.New("managed RabbitMQ supports a standalone native broker; select existing for a cluster")
	}
	return nil
}
func inspect(c settings) (*snapshot, error) {
	s, err := brokerStatus(c)
	if err != nil {
		return nil, err
	}
	pid, err := mainPID(c)
	if err != nil || pid != string(s.PID) || pid == "0" {
		return nil, errors.New("RabbitMQ CLI must address the selected local systemd broker")
	}
	proc := filepath.Join("/proc", pid)
	comm, err := os.ReadFile(filepath.Join(proc, "comm"))
	if err != nil || strings.TrimSpace(string(comm)) != "beam.smp" {
		return nil, errors.New("selected RabbitMQ MainPID is not a local Erlang VM")
	}
	stat, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 20 {
		return nil, errors.New("invalid process identity")
	}
	if len(s.Alarms) > 0 || s.Maintenance {
		return nil, errors.New("RabbitMQ has alarms or is under maintenance")
	}
	var plugins struct {
		Plugins []struct {
			Name, Enabled string
			Running       bool
		}
	}
	if err = command(c, "rabbitmq-plugins", &plugins, "list", "--formatter=json"); err != nil {
		return nil, err
	}
	for _, p := range plugins.Plugins {
		if p.Name == "rabbitmq_prometheus" {
			enabled := p.Enabled != "not_enabled"
			if enabled != p.Running {
				return nil, errors.New("RabbitMQ Prometheus has pending or failed activation")
			}
			if err = standalone(c); err != nil {
				return nil, err
			}
			return &snapshot{[]string{pid, fields[19]}, s.Config, s.PluginsFile, enabled, s.Plugins, s.Listeners}, nil
		}
	}
	return nil, errors.New("RabbitMQ distribution does not provide rabbitmq_prometheus")
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func unitDigest(c settings) (string, error) {
	b, err := output(15*time.Second, "systemctl", "cat", c["rabbitmq_service"])
	return digest(b), err
}
func hasListener(list []map[string]any, port int, private bool) bool {
	for _, l := range list {
		if l["protocol"] == "http/prometheus" && l["port"] == float64(port) && (!private || l["interface"] == "127.0.0.1") {
			return true
		}
	}
	return false
}
func addresses(s *snapshot) []string {
	a := []string{}
	for _, l := range s.Listeners {
		a = append(a, fmt.Sprintf("%v\x00%v\x00%v", l["protocol"], l["interface"], l["port"]))
	}
	slices.Sort(a)
	return a
}
func ready(c settings, p *plan, restore bool) error {
	s, err := inspect(c)
	if err != nil {
		return err
	}
	if restore {
		if !slices.Equal(s.Plugins, p.Before.Plugins) || !reflect.DeepEqual(addresses(s), addresses(p.Before)) {
			return errors.New("RabbitMQ rollback did not restore previous plugins/listeners")
		}
		return nil
	}
	port, _ := strconv.Atoi(c["rabbitmq_port"])
	if !s.Enabled || !hasListener(s.Listeners, port, true) {
		return errors.New("RabbitMQ did not activate its private Prometheus listener")
	}
	b, status, err := metricsources.Fetch(fmt.Sprintf("http://127.0.0.1:%d/metrics", port), 5*time.Second, (8<<20)+1)
	if err != nil || status != 200 || len(b) > 8<<20 || !bytes.Contains(b, []byte("rabbitmq_identity_info{")) {
		return errors.New("RabbitMQ Prometheus endpoint did not return valid broker metrics")
	}
	result := metricsources.RabbitCheck(c)
	if result.OK == nil {
		fmt.Println("RabbitMQ:", result.Detail)
	}
	return result.Require()
}

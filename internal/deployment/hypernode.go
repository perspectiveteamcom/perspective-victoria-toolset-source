package deployment

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
)

// hypernodePorts allocates per-project loopback ports. Hypernode runs several
// project bundles as the same app user on one node, so fixed ports would
// collide. The allocation is derived from the project slug and stays inside the
// registered local range; every generated config references the same values.
type hypernodePorts struct {
	Collector        int // OTLP HTTP receiver
	Health           int // Collector health check
	CollectorMetrics int // Collector self-scrape (Prometheus)
	VMAgent          int // vmagent scrape listener
	RUM              int // rum-gateway loopback listener (storefront proxy target)
	Profile          int // profile-gateway loopback listener
}

// base is a registered dynamic-port start (IANA local range 49152-65535).
// 13 ports per project keeps adjacent allocations separated.
const hypernodePortBase = 49252

func (s Settings) hypernodePorts() hypernodePorts {
	sum := sha256.Sum256([]byte(s.Slug))
	offset := int(sum[0]) | int(sum[1])<<8
	origin := hypernodePortBase + (offset%1000)*13
	return hypernodePorts{
		Collector:        origin,
		Health:           origin + 1,
		CollectorMetrics: origin + 2,
		VMAgent:          origin + 3,
		RUM:              origin + 4,
		Profile:          origin + 5,
	}
}

// hypernodeStatePath is the durable, app-owned directory that survives
// Magento release switches and agent upgrades: queues, offsets, positions.
func (s Settings) hypernodeStatePath() string {
	return filepath.Join(s.AgentRoot, "state")
}

// hypernodeReleases holds one versioned directory per installed bundle release.
func (s Settings) hypernodeReleases() string {
	return filepath.Join(s.AgentRoot, "releases")
}

func (b bundle) hypernode() error {
	ports := b.Settings.hypernodePorts()
	if err := b.file("agent/agent.env", envText(b.gatewayEnv(), "%s=%s\n"), 0600); err != nil {
		return err
	}
	if err := b.copyNative("observability-agent", "observability-agent"); err != nil {
		return err
	}
	if err := b.copyNative("run-with-telemetry", "run-with-telemetry"); err != nil {
		return err
	}
	if b.Binaries != "" {
		if err := b.binaries(); err != nil {
			return err
		}
	}
	if err := b.hypernodePrograms(ports); err != nil {
		return err
	}
	return b.agentDocs()
}

// hypernodePrograms renders Supervisor program definitions for the app user.
// Hypernode Supervisor (docs.hypernode.com) reads /data/web/supervisor/*.conf;
// program names, state directories and ports are per-project to avoid
// collisions between bundles on the same node.
func (b bundle) hypernodePrograms(ports hypernodePorts) error {
	state := b.Settings.hypernodeStatePath()
	type program struct {
		name     string
		command  string
		profiles string // extra environment pairs, comma-separated key="value"
	}
	programs := []program{
		{"collector", "bin/otelcol-contrib --config=releases/current/collector.yaml --feature-gates=-confmap.strictMode", ""},
		{"vmagent", fmt.Sprintf("bin/vmagent-prod -httpListenAddr=127.0.0.1:%d -promscrape.config=releases/current/scrape.yml -remoteWrite.url=%s/prometheus/api/v1/write -remoteWrite.bearerTokenFile=write-token -remoteWrite.tmpDataPath=%s -remoteWrite.maxDiskUsagePerURL=1GB -memory.allowedBytes=128MiB", ports.VMAgent, strings.TrimRight(b.Endpoint, "/"), filepath.Join(state, "metrics")), ""},
	}
	if b.Has("rum") {
		programs = append(programs, program{"rum-gateway", "gateways/rum-gateway", fmt.Sprintf("GATEWAY_LISTEN_HOST=\"127.0.0.1\",GATEWAY_LISTEN_PORT=\"%d\"", ports.RUM)})
	}
	if b.Has("profiles") {
		programs = append(programs, program{"profile-gateway", "gateways/profile-gateway", fmt.Sprintf("GATEWAY_LISTEN_HOST=\"127.0.0.1\",GATEWAY_LISTEN_PORT=\"%d\",PROFILE_QUEUE_DIR=\"%s\"", ports.Profile, filepath.Join(state, "profiles"))})
	}
	var out strings.Builder
	out.WriteString("; Supervisor programs for the " + b.Slug + " observability agent.\n")
	out.WriteString("; Managed by observability-agent hypernode; hand edits are overwritten on upgrade.\n")
	for _, p := range programs {
		fmt.Fprintf(&out, "\n[program:observability-%s-%s]\n", b.Slug, p.name)
		out.WriteString("command=" + p.command + "\n")
		out.WriteString("directory=" + b.AgentRoot + "\n")
		out.WriteString("autostart=true\nautorestart=true\nstartsecs=3\nstartretries=10\nstopwaitsecs=30\nstopsignal=TERM\n")
		out.WriteString("environment=" + p.profiles + "\n")
		out.WriteString("stdout_logfile=" + filepath.Join(state, "supervisor", p.name+"-stdout.log") + "\n")
		out.WriteString("stderr_logfile=" + filepath.Join(state, "supervisor", p.name+"-stderr.log") + "\n")
		out.WriteString("stdout_logfile_maxbytes=20MB\nstderr_logfile_maxbytes=20MB\nstdout_logfile_backups=2\nstderr_logfile_backups=2\n")
	}
	return b.file("agent/supervisor.conf", out.String(), 0600)
}

// hypernodeLocalBind rewrites collector, gateway and scrape listeners that the
// generic edge renderer bound with the native fixed ports. It is called from
// write() instead of reusing b.local() to keep the hypernode allocation the
// single source of truth.
func (b bundle) hypernodeLocalBind(c object, ports hypernodePorts) error {
	pipelines := child(child(c, "service"), "pipelines")
	receiver := child(c, "receivers")
	ext := child(c, "extensions")
	service := child(c, "service")
	if receiver == nil || pipelines == nil || ext == nil || service == nil {
		return errors.New("invalid collector template")
	}
	if err := set(receiver, "127.0.0.1:"+strconv.Itoa(ports.Collector), "otlp", "protocols", "http", "endpoint"); err != nil {
		return err
	}
	if err := set(ext, "127.0.0.1:"+strconv.Itoa(ports.Health), "health_check", "endpoint"); err != nil {
		return err
	}
	if err := set(ext, b.Settings.hypernodeStatePath()+"/collector", "file_storage", "directory"); err != nil {
		return err
	}
	if err := set(service, "127.0.0.1", "telemetry", "metrics", "readers", 0, "pull", "exporter", "prometheus", "host"); err != nil {
		return err
	}
	if err := set(service, ports.CollectorMetrics, "telemetry", "metrics", "readers", 0, "pull", "exporter", "prometheus", "port"); err != nil {
		return err
	}
	var paths []string
	for _, name := range []string{"system.log", "exception.log", "cron.log"} {
		paths = append(paths, b.MagentoRoot+"/var/log/"+name)
	}
	return set(receiver, paths, "filelog/magento", "include")
}

// hypernodeCheckBind fails early when a fixed port from the allocation is
// already taken on this host by something other than our bundle. Called by
// preflight on the node; the central renderer only records the values.
func hypernodeCheckBind(ports hypernodePorts) error {
	for name, port := range map[string]int{"collector": ports.Collector, "health": ports.Health, "collector-metrics": ports.CollectorMetrics, "vmagent": ports.VMAgent, "rum": ports.RUM, "profile": ports.Profile} {
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			return fmt.Errorf("port %d (%s) is not available on loopback", port, name)
		}
		if err = ln.Close(); err != nil {
			return err
		}
	}
	return nil
}

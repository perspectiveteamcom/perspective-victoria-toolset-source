package metricsources

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/listeners"
	"victoria/observability-agent/internal/nginx"
)

func NodeAddress(c hostconfig.Settings) string {
	if address := c["node_address"]; c["node_mode"] == "existing" && address != "" {
		return address
	}
	return "127.0.0.1:9100"
}
func RabbitManaged(c hostconfig.Settings) bool {
	return c["metric_rabbitmq"] == "yes" && c["rabbitmq_mode"] == "managed"
}
func ValidPort(s string, min int) bool {
	p, err := strconv.Atoi(s)
	return err == nil && p >= min && p <= 65535
}
func address(value string) (*url.URL, error) {
	u, err := url.Parse("http://" + value)
	if err != nil || u.Hostname() == "" || !ValidPort(u.Port(), 1) || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("expected host:port without a path or credentials")
	}
	return u, nil
}
func Validate(c hostconfig.Settings) error {
	if c["metric_node"] == "yes" {
		switch c["node_mode"] {
		case "", "managed", "existing":
		default:
			return errors.New("choose existing or managed node exporter")
		}
		u, err := address(NodeAddress(c))
		if err != nil || !net.ParseIP(u.Hostname()).IsLoopback() {
			return errors.New("node exporter must be a loopback IP:port")
		}
	}
	if c["metric_nginx"] == "yes" {
		switch c["nginx_status_mode"] {
		case "", "existing", "managed":
		default:
			return errors.New("choose existing or managed Nginx status")
		}
		if err := nginx.ValidateStatus(c); err != nil {
			return err
		}
		u, err := url.Parse(nginx.Endpoint(c))
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") || (u.Port() != "" && !ValidPort(u.Port(), 1)) {
			return errors.New("invalid Nginx status URL")
		}
	}
	if c["metric_rabbitmq"] != "yes" {
		return nil
	}
	switch c["rabbitmq_mode"] {
	case "", "managed", "existing":
	default:
		return errors.New("choose existing or managed RabbitMQ metrics")
	}
	if RabbitManaged(c) {
		for _, k := range []string{"rabbitmq_ctl", "rabbitmq_config"} {
			p := c[k]
			if k == "rabbitmq_config" && (p == "" || p == "auto") {
				continue
			}
			if !regexp.MustCompile("^/[A-Za-z0-9_./-]+$").MatchString(p) || strings.Contains("/"+p+"/", "/../") || strings.Contains("/"+p+"/", "/./") {
				return errors.New("invalid " + k)
			}
		}
		if !regexp.MustCompile(`^[A-Za-z0-9_.@-]+\.service$`).MatchString(c["rabbitmq_service"]) || !ValidPort(c["rabbitmq_port"], 1024) {
			return errors.New("invalid RabbitMQ service or port")
		}
		port, _ := strconv.Atoi(c["rabbitmq_port"])
		if c["address_rabbitmq"] != "127.0.0.1:"+strconv.Itoa(port) {
			return errors.New("managed RabbitMQ address must match its private listener")
		}
	}
	if _, err := address(c["address_rabbitmq"]); err != nil {
		return err
	}
	switch c["rabbitmq_metrics_path"] {
	case "", "/metrics", "/metrics/per-object", "/metrics/detailed":
		return nil
	}
	return errors.New("invalid RabbitMQ metrics path")
}
func ExistingNode(c hostconfig.Settings) error {
	if c["metric_node"] != "yes" || c["node_mode"] != "existing" {
		return nil
	}
	if err := Validate(c); err != nil {
		return err
	}
	u, _ := address(NodeAddress(c))
	p, _ := strconv.Atoi(u.Port())
	own := "observability-" + c["project"] + "-node.service"
	for _, os := range listeners.Lookup(p) {
		for _, o := range os {
			for _, unit := range o.Units {
				if unit == own {
					return errors.New("node exporter belongs to the current project setup")
				}
			}
		}
	}
	r := probe("node", "http://"+NodeAddress(c)+"/metrics")
	return r.Require()
}

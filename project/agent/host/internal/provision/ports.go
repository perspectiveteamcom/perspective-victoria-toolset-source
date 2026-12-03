package provision

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/listeners"
	"victoria/observability-agent/internal/metricsources"
	"victoria/observability-agent/internal/nginx"
)

type settings = hostconfig.Settings
type port struct {
	key, label string
	value      int
}

func ports(c settings) ([]port, error) {
	names := [][2]string{{"collector_port", "OTLP HTTP"}, {"metrics_port", "Collector metrics"}, {"vmagent_port", "vmagent"}, {"health_port", "Collector health"}}
	if c.Has("rum") {
		names = append(names, [2]string{"rum_port", "RUM gateway"})
	}
	if c.Has("profiles") {
		names = append(names, [2]string{"profiles_port", "Profile gateway"})
	}
	if c["server_module"] == "ObservabilityCompat" {
		names = append(names, [2]string{"zipkin_port", "Zipkin"})
	}
	if nginx.Managed(c) {
		names = append(names, [2]string{"nginx_status_port", "Nginx status"})
	}
	var result []port
	for _, k := range names {
		v, err := strconv.Atoi(c[k[0]])
		if err != nil {
			return nil, errors.New("invalid port: " + k[0])
		}
		result = append(result, port{k[0], k[1], v})
	}
	for _, x := range []struct {
		name string
		port int
	}{{"node", 9100}, {"redis", 9121}, {"mysql", 9104}, {"fpm", 9253}, {"opensearch", 9114}, {"varnish", 9115}} {
		if c["metric_"+x.name] == "yes" && (x.name != "node" || c["node_mode"] != "existing") {
			result = append(result, port{"metric_" + x.name, x.name + " exporter", x.port})
		}
	}
	return result, nil
}
func distinct(c settings) error {
	bindings, err := ports(c)
	if err != nil {
		return err
	}
	assigned := map[int]string{}
	labels := map[string]string{}
	var values []port
	for _, p := range bindings {
		labels[p.key] = p.label + " (" + p.key + ")"
		if strings.HasPrefix(p.key, "metric_") {
			values = append(values, p)
		}
	}
	for key, s := range c {
		if !strings.HasSuffix(key, "_port") || (key == "nginx_status_port" && !nginx.Managed(c)) || (key == "rabbitmq_port" && !metricsources.RabbitManaged(c)) {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return errors.New("invalid port: " + key)
		}
		values = append(values, port{key, key, n})
	}
	for _, p := range values {
		label := labels[p.key]
		if label == "" {
			label = p.key
		}
		if old, ok := assigned[p.value]; ok {
			return fmt.Errorf("Порт %d призначений одночасно для %s та %s. Виберіть різні порти.", p.value, old, label)
		}
		assigned[p.value] = label
	}
	return nil
}
func conflicts(c settings, preflight bool, out io.Writer) error {
	bindings, err := ports(c)
	if err != nil {
		return err
	}
	var owned []string
	for _, component := range strings.Fields("collector vmagent rum profiles node redis mysql fpm opensearch blackbox") {
		unit := "observability-" + c["project"] + "-" + component + ".service"
		if st, err := os.Stat(filepath.Join("/etc/systemd/system", unit)); err == nil && st.Mode().IsRegular() {
			owned = append(owned, unit)
		}
	}
	for _, p := range bindings {
		server, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", p.value))
		if err == nil {
			server.Close()
			continue
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			return err
		}
		owners := listeners.Lookup(p.value)
		if p.key == "nginx_status_port" {
			own, err := nginx.OwnListener(c, owners)
			if err != nil {
				return err
			}
			if own {
				continue
			}
		}
		if preflight && owners.All(func(o listeners.Owner) bool {
			for _, s := range o.Units {
				if slices.Contains(owned, s) {
					return true
				}
			}
			return false
		}) {
			continue
		}
		if _, err = fmt.Fprintf(out, "%s\x00%s\x00%d\x00%s\x00", p.key, p.label, p.value, owners.String()); err != nil {
			return err
		}
	}
	return nil
}

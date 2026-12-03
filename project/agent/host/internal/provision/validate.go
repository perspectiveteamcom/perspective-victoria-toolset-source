package provision

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/metricsources"
	"victoria/observability-agent/internal/release"
	"victoria/observability-agent/internal/sqlprobe"
)

func match(re, value string) bool { return regexp.MustCompile("^(?:" + re + ")$").MatchString(value) }
func absolute(p string, dedicated bool) error {
	if !match("/[A-Za-z0-9_./-]+", p) || slices.Contains(strings.Split(p, "/"), ".") || slices.Contains(strings.Split(p, "/"), "..") {
		return errors.New("use an absolute path without spaces or dot segments: " + p)
	}
	if dedicated && slices.Contains(strings.Fields("/ /opt /usr /usr/local /etc /var /var/lib /home /root /srv /tmp /var/tmp /var/log"), filepath.Clean(p)) {
		return errors.New("choose a dedicated subdirectory: " + p)
	}
	return nil
}
func under(path, root string) bool { return path == root || strings.HasPrefix(path, root+"/") }
func location(c settings) error {
	var paths []string
	for _, k := range strings.Fields("agent_root state_root magento_root") {
		p, err := hostconfig.Resolve(c[k])
		if err != nil {
			return err
		}
		if err = absolute(p, true); err != nil {
			return err
		}
		if k != "magento_root" {
			for _, root := range strings.Fields("/etc /usr /bin /sbin /lib /lib64 /boot /proc /sys /dev /run /var/lib/observability-setup") {
				if under(p, root) {
					return errors.New("choose a dedicated data directory for " + k)
				}
			}
		}
		for _, previous := range paths {
			if under(p, previous) || under(previous, p) {
				return errors.New("Magento, agent and queue directories must be separate")
			}
		}
		paths = append(paths, p)
	}
	info, err := os.Stat(filepath.Join(c["magento_root"], "bin/magento"))
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("no bin/magento under " + c["magento_root"])
	}
	return nil
}
func Validate(c settings) error {
	if p := hostconfig.Provider(c); p != "otel" && p != "none" {
		return errors.New("unsupported tracing provider")
	}
	for _, k := range strings.Fields("agent_root magento_root state_root bin_dir log_root") {
		if err := absolute(c[k], true); err != nil {
			return err
		}
	}
	for _, k := range strings.Fields("php_bin phpize php_config fpm_bin fpm_config fpm_pool_dir cli_ini_dir fpm_ini_dir python_bin nginx_bin nginx_main nginx_vhost supervisor_config") {
		if p := c[k]; p != "" {
			if err := absolute(p, false); err != nil {
				return err
			}
		}
	}
	for _, k := range strings.Fields("user agent_user agent_group fpm_pool") {
		if k == "agent_group" && c[k] == "" {
			continue
		}
		if !match("[a-zA-Z_][a-zA-Z0-9_-]{0,47}", c[k]) {
			return errors.New("invalid " + k)
		}
	}
	u, err := user.Lookup(c["user"])
	if err != nil {
		return err
	}
	if u.Uid == "0" {
		return errors.New("Magento deployment user must not be root")
	}
	if _, err := release.Paths(c); err != nil {
		return err
	}
	for _, g := range strings.Fields(c["supervisor_groups"]) {
		if !match("[A-Za-z0-9_.-]+", g) {
			return errors.New("invalid Supervisor group")
		}
	}
	if c["supervisor_config"] != "" && strings.TrimSpace(c["supervisor_groups"]) == "" {
		return errors.New("select the Supervisor groups to update")
	}
	if c["metric_fpm"] == "yes" {
		if c["php_version"] == "7.4" {
			return errors.New("separate FPM status listener needs PHP 8+")
		}
		if !match(`127\.0\.0\.1:[0-9]{4,5}`, c["fpm_status_address"]) {
			return errors.New("FPM status must use a private loopback TCP port")
		}
	}
	for _, unit := range append(strings.Fields(c["consumers"]), c["fpm_service"]) {
		if unit != "" && !match(`[A-Za-z0-9_@.-]+\.service`, unit) {
			return errors.New("use a systemd .service name: " + unit)
		}
	}
	if !match("[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}", c["node"]) {
		return errors.New("invalid node name")
	}
	if !match("[a-zA-Z0-9][a-zA-Z0-9.-]*", c["hostname"]) {
		return errors.New("invalid hostname")
	}
	for _, k := range strings.Fields("collector_port metrics_port vmagent_port health_port rum_port profiles_port zipkin_port") {
		if !metricsources.ValidPort(c[k], 1024) {
			return errors.New("invalid port: " + k)
		}
	}
	switch c["fpm_mode"] {
	case "", "existing":
	case "isolated":
		if !match(`127\.0\.0\.1:[0-9]{4,5}`, c["isolated_fpm_listen"]) || !metricsources.ValidPort(strings.TrimPrefix(c["isolated_fpm_listen"], "127.0.0.1:"), 1024) {
			return errors.New("invalid private isolated FPM listener")
		}
		if _, err = fpm.Timeout(c, false); err != nil {
			return err
		}
		if _, err = fpm.Timeout(c, true); err != nil {
			return err
		}
		if c["nginx_bin"] == "" || c["nginx_main"] == "" {
			return errors.New("isolated FPM requires nginx_bin and nginx_main")
		}
	default:
		return errors.New("unknown FPM mode")
	}
	if err = distinct(c); err != nil {
		return err
	}
	locales, ok := c["locales"]
	if !ok {
		locales = "en_US"
	}
	if !match("[a-z]{2,3}_[A-Z]{2}(?: [a-z]{2,3}_[A-Z]{2})*", locales) {
		return errors.New("locales must look like en_US uk_UA")
	}
	for _, name := range strings.Fields(c["metric_services"]) {
		if !slices.Contains(strings.Fields("node redis mysql fpm opensearch rabbitmq varnish nginx -"), name) {
			return errors.New("unknown metric service")
		}
	}
	if err = metricsources.Validate(c); err != nil {
		return err
	}
	if err = location(c); err != nil {
		return err
	}
	for k, v := range c {
		if strings.ContainsAny(v, "\n\r\x00") {
			return fmt.Errorf("multiline value: %s", k)
		}
	}
	if c["cron_metrics"] == "yes" {
		_, err = sqlprobe.Receiver(c)
	}
	return err
}

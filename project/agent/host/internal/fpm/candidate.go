package fpm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/release"
)

func PrivateListener(address string) bool {
	m := regexp.MustCompile(`^127\.0\.0\.1:([0-9]{4,5})$`).FindStringSubmatch(address)
	if m == nil {
		return false
	}
	p, err := strconv.Atoi(m[1])
	return err == nil && p >= 1024 && p <= 65535
}
func candidateListeners(c hostconfig.Settings, original effectivePools, pool map[string]string) error {
	addresses := []string{c["isolated_fpm_listen"]}
	pool["listen"] = addresses[0]
	pool["pm.status_listen"] = "undefined"
	if c["metric_fpm"] == "yes" {
		addresses = append(addresses, c["fpm_status_address"])
		if addresses[0] == addresses[1] {
			return errors.New("application and status listeners must differ")
		}
		pool["pm.status_path"] = "/fpm-status"
		pool["pm.status_listen"] = addresses[1]
	}
	active, err := Inspect(c, nil)
	if err != nil {
		return err
	}
	for _, addr := range addresses {
		if !PrivateListener(addr) {
			return errors.New("expected unprivileged loopback FPM listener")
		}
		for _, p := range original {
			if p["listen"] == addr || p["pm.status_listen"] == addr {
				return errors.New("listener already assigned to source FPM pool")
			}
		}
		listener, err := net.Listen("tcp4", addr)
		if err == nil {
			listener.Close()
		} else if !errors.Is(err, syscall.EADDRINUSE) || active == nil || !active.Running || !slices.Contains(active.Listeners, addr) {
			return fmt.Errorf("isolated FPM listener unavailable: %s", addr)
		}
	}
	return nil
}
func PrepareCandidate(settings, dest string, out io.Writer) error {
	c, err := hostconfig.Load(settings)
	if err != nil {
		return err
	}
	original, err := Effective(c, c["fpm_config"], "", "", nil)
	if err != nil {
		return err
	}
	source, err := IsolationSource(c, original)
	if err != nil {
		return err
	}
	pool := map[string]string{}
	bootstrap := regexp.MustCompile(`^php_(?:admin_)?(?:value|flag)\[(?:auto_prepend_file|auto_append_file|opcache\.preload|extension|zend_extension)\]$`)
	for k, v := range original[c["fpm_pool"]] {
		if v != "" && v != "undefined" && (k == "chroot" || bootstrap.MatchString(k) && v != "none") {
			return errors.New("FPM pool needs explicit path or extension mapping: " + k)
		}
		pool[k] = v
	}
	if err = candidateListeners(c, original, pool); err != nil {
		return err
	}
	env, err := hostconfig.EnvironmentFile(filepath.Join(c["agent_root"], "php-next.env"))
	if err != nil {
		return err
	}
	for k, v := range env.Values {
		pool["env["+k+"]"] = v
	}
	base := filepath.Join(c["agent_root"], "php-runtime/otel/sapi/fpm")
	ini, scan := filepath.Join(base, "php.ini"), filepath.Join(base, "conf.d")
	pool["env[PHPRC]"], pool["env[PHP_INI_SCAN_DIR]"], pool["listen.allowed_clients"] = ini, scan, "127.0.0.1"
	plan, err := release.Paths(c)
	if err != nil {
		return err
	}
	if dir := pool["chdir"]; dir != "" && dir != "undefined" {
		target, err := hostconfig.Resolve(c["magento_root"])
		if err != nil {
			return err
		}
		prefixes := []string{c["magento_root"]}
		if plan != nil {
			target = plan.Candidate
			prefixes = []string{plan.Link, plan.Previous}
		}
		for _, prefix := range prefixes {
			if dir == prefix || strings.HasPrefix(dir, prefix+"/") {
				pool["chdir"] = target + strings.TrimPrefix(dir, prefix)
				break
			}
		}
	}
	root, err := hostconfig.Resolve(filepath.Join(c["agent_root"], "php-runtime"))
	if err != nil {
		return err
	}
	real, err := hostconfig.Resolve(dest)
	if err != nil || !within(real, root) {
		return errors.New("use new directory under the private project PHP runtime")
	}
	conf := filepath.Join(dest, "php-fpm.conf")
	unit := filepath.Join(dest, "service.conf")
	for _, p := range []string{c["fpm_bin"], conf, ini, scan} {
		if !filepath.IsAbs(p) || !regexp.MustCompile(`^/[A-Za-z0-9_./+-]+$`).MatchString(p) {
			return errors.New("invalid absolute service path")
		}
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	text, err := renderCandidate(pool, original["global"], c["fpm_pool"])
	if err != nil {
		return err
	}
	if err = hostconfig.Write(conf, []byte(text), 0600); err != nil {
		return err
	}
	checked, err := Effective(c, conf, ini, scan, nil)
	if err != nil {
		return err
	}
	if len(checked) != 2 {
		return errors.New("candidate contains an unexpected pool")
	}
	actual := checked[c["fpm_pool"]]
	for k, v := range pool {
		s, ok := actual[k]
		if !ok {
			s = "undefined"
		}
		if s != v {
			return errors.New("candidate effective pool differs for " + k)
		}
	}
	for _, k := range globalSettings {
		if v := original["global"][k]; v != "" && v != "undefined" && checked["global"][k] != v {
			return errors.New("candidate effective globals differ for " + k)
		}
	}
	service := "[Unit]\nDescription=Magento " + c["project"] + " isolated PHP-FPM\nAfter=network.target\n\n[Service]\nType=simple\nEnvironment=\"PHP_INI_SCAN_DIR=" + scan + "\"\nExecStart=" + c["fpm_bin"] + " --nodaemonize --fpm-config " + conf + " -c " + ini + " --force-stderr\nExecReload=/bin/kill -USR2 $MAINPID\nKillSignal=SIGQUIT\nTimeoutStopSec=60\nRestart=on-failure\nRestartSec=3\n\n[Install]\nWantedBy=multi-user.target\n"
	if err = hostconfig.Write(unit, []byte(service), 0600); err != nil {
		return err
	}
	hash, err := hostconfig.LegacyDigest(actual)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"source": source, "source_listener": original[c["fpm_pool"]]["listen"], "listener": pool["listen"], "config": conf, "unit": unit, "service": "observability-" + c["project"] + "-php.service", "effective_pool_sha256": hash, "activated": false})
}

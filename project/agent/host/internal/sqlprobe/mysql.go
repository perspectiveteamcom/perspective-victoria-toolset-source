package sqlprobe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

func mysqlArgs(c settings, agent, config string) ([]string, error) {
	unit := filepath.Join(agent, "exporters", "observability-"+c["project"]+"-mysql.service")
	b, err := os.ReadFile(unit)
	if err != nil {
		return nil, err
	}
	m := regexp.MustCompile(`(?m)^ExecStart=(.+)$`).FindAllStringSubmatch(string(b), -1)
	if len(m) != 1 {
		return nil, errors.New("MySQL preflight requires one generated exporter command")
	}
	words, err := hostconfig.Words(m[0][1])
	if err != nil || len(words) == 0 || words[0] != filepath.Join(c["bin_dir"], "mysqld_exporter") {
		return nil, errors.New("MySQL exporter executable differs from bin_dir")
	}
	e, err := hostconfig.EnvironmentFile(filepath.Join(agent, "exporters/exporters.env"))
	if err != nil {
		return nil, err
	}
	var address string
	if err = json.Unmarshal([]byte(e.Values["MYSQL_ADDRESS"]), &address); err != nil || address == "" || strings.ContainsAny(address, "\r\n\x00") {
		return nil, errors.New("invalid MySQL exporter address")
	}
	count := map[string]int{}
	args := []string{}
	for _, arg := range words[1:] {
		key, _, _ := strings.Cut(arg, "=")
		count[key]++
		switch key {
		case "--web.listen-address":
			arg = "--web.listen-address=127.0.0.1:0"
		case "--config.my-cnf":
			if arg != "--config.my-cnf="+filepath.Join(c["agent_root"], "exporters/mysql-exporter.cnf") {
				return nil, errors.New("exporter must use staged credentials")
			}
			arg = "--config.my-cnf=" + config
		case "--mysqld.address":
			if arg != "--mysqld.address=${MYSQL_ADDRESS}" {
				return nil, errors.New("exporter must use configured MYSQL_ADDRESS")
			}
			arg = "--mysqld.address=" + address
		case "--log.format":
			continue
		}
		if strings.ContainsAny(arg, "$%") {
			return nil, errors.New("unsupported MySQL exporter variable expansion")
		}
		args = append(args, arg)
	}
	for _, k := range []string{"--web.listen-address", "--config.my-cnf", "--mysqld.address"} {
		if count[k] != 1 {
			return nil, errors.New("missing or duplicate MySQL exporter option: " + k)
		}
	}
	return append(args, "--log.format=json"), nil
}
func mysqlBinary(c settings, agent, dest string) error {
	name := "mysqld_exporter"
	source := filepath.Join(agent, "bin", name)
	st, err := os.Stat(source)
	packaged := err == nil
	if os.IsNotExist(err) {
		source = filepath.Join(c["bin_dir"], name)
		st, err = os.Stat(source)
	}
	if err != nil || !st.Mode().IsRegular() || (!packaged && st.Mode().Perm()&0111 == 0) {
		return errors.New("missing MySQL exporter executable")
	}
	b, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if packaged {
		dir := filepath.Dir(source)
		var manifest []struct{ Binary, Architecture, SHA256 string }
		if err = hostconfig.Read(filepath.Join(dir, "manifest.json"), &manifest); err != nil {
			return err
		}
		sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
		if err != nil {
			return err
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(b))
		records, matches := 0, 0
		for _, row := range manifest {
			if row.Binary == name {
				records++
				if row.Architecture != runtime.GOARCH || row.SHA256 != sum {
					return errors.New("MySQL exporter bundle checksum or architecture mismatch")
				}
			}
		}
		for _, line := range strings.Split(string(sums), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[1] == name {
				matches++
				if fields[0] != sum {
					return errors.New("MySQL exporter bundle checksum mismatch")
				}
			}
		}
		if records != 1 || matches != 1 {
			return errors.New("invalid MySQL exporter checksum manifest")
		}
	}
	return hostconfig.Write(dest, b, 0755)
}

var mysqlUp = regexp.MustCompile(`(?m)^mysql_up\s+([^\s]+)$`)
var collectorSample = regexp.MustCompile(`(?m)^mysql_exporter_collector_success\{collector="(collect\.[a-zA-Z0-9_.]+)"\}\s+([^\s]+)$`)

func inspectMetrics(ctx context.Context, address string, deadline time.Time) (int, error) {
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := http.Client{Timeout: max(100*time.Millisecond, time.Until(deadline)), Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/metrics", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-Prometheus-Scrape-Timeout-Seconds", "5")
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("invalid response or connection/query timed out")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil || resp.StatusCode != 200 || len(b) > 8<<20 {
		return 0, errors.New("exporter did not return a complete metrics response")
	}
	up := mysqlUp.FindAllSubmatch(b, -1)
	if len(up) != 1 {
		return 0, errors.New("DB connection failed")
	}
	v, err := strconv.ParseFloat(string(up[0][1]), 64)
	if err != nil || v != 1 {
		return 0, errors.New("DB connection failed")
	}
	seen := map[string]bool{}
	failed := []string{}
	for _, m := range collectorSample.FindAllSubmatch(b, -1) {
		name := string(m[1])
		if seen[name] {
			return 0, errors.New("duplicate collector results")
		}
		seen[name] = true
		v, err := strconv.ParseFloat(string(m[2]), 64)
		if err != nil || v != 1 {
			failed = append(failed, name)
		}
	}
	if !seen["collect.global_status"] || !seen["collect.global_variables"] {
		return 0, errors.New("required status/variables collector results are missing")
	}
	if len(failed) > 0 {
		return 0, errors.New("collector failed: " + strings.Join(failed, ", "))
	}
	return len(seen), nil
}
func mysql(ctx context.Context, c settings, agent string, out io.Writer) error {
	if c["metric_mysql"] != "yes" || !c.Has("infrastructure") {
		return nil
	}
	uid, gid, err := identity(c["agent_user"])
	if err != nil {
		return err
	}
	base := os.Getenv("TMPDIR")
	if base == "" {
		base = "/var/tmp"
	}
	dir, err := os.MkdirTemp(base, "mysql-check-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = os.Chown(dir, 0, gid); err != nil {
		return err
	}
	if err = os.Chmod(dir, 0750); err != nil {
		return err
	}
	cfg := filepath.Join(dir, "mysql-exporter.cnf")
	exe := filepath.Join(dir, "mysqld_exporter")
	args, err := mysqlArgs(c, agent, cfg)
	if err != nil {
		return err
	}
	if err = mysqlBinary(c, agent, exe); err != nil {
		return err
	}
	secret, err := os.ReadFile(filepath.Join(agent, "exporters/mysql-exporter.cnf"))
	if err != nil {
		return err
	}
	if err = hostconfig.Write(cfg, secret, 0640); err != nil {
		return err
	}
	if err = os.Chown(cfg, 0, gid); err != nil {
		return err
	}
	u, err := user.Lookup(c["agent_user"])
	if err != nil {
		return err
	}
	ids, err := u.GroupIds()
	if err != nil {
		return err
	}
	credential := &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	for _, value := range ids {
		id, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return err
		}
		credential.Groups = append(credential.Groups, uint32(id))
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: credential}
	p, err := start(cmd)
	if err != nil {
		return errors.New("MySQL preflight cannot start the exporter; check its ABI and executable temporary directory")
	}
	defer p.stop()
	deadline := time.Now().Add(10 * time.Second)
	var address string
	bound := p.wait(ctx, deadline, func() bool {
		for _, line := range strings.Split(p.diagnostics(), "\n") {
			var record struct{ Msg, Address string }
			if json.Unmarshal([]byte(line), &record) == nil && record.Msg == "Listening on" && regexp.MustCompile(`^127\.0\.0\.1:[0-9]{1,5}$`).MatchString(record.Address) {
				address = record.Address
				return true
			}
		}
		return false
	})
	if !bound {
		err = errors.New("exporter did not open its temporary loopback listener")
	} else {
		var count int
		count, err = inspectMetrics(ctx, address, deadline)
		if err == nil {
			fmt.Fprintf(out, "MySQL: verified all %d collectors as the agent user\n", count)
			return nil
		}
	}
	reason := p.reason([][2]string{{"1045", "authentication rejected"}, {"1698", "authentication rejected"}, {"1142", "collector permission denied"}, {"1227", "collector permission denied"}, {"certificate", "TLS certificate verification failed"}, {"connection refused", "connection refused"}, {"no such host", "DB hostname not found"}, {"deadline exceeded", "connection/query timed out"}, {"timeout", "connection/query timed out"}}, err.Error())
	hint := "Check the monitoring credentials, address and selected collectors."
	if reason == "authentication rejected" {
		hint = "Verify using mariadb (or mysql) --no-defaults --protocol=TCP -h HOST -P PORT -u USER -p. Check account host and authentication method in mysql-monitoring.md."
	}
	return errors.New("MySQL preflight: " + reason + ". " + hint + " Active agent configuration was not replaced.")
}

package sqlprobe

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

//go:embed cron-queries.json
var queries string

type settings = hostconfig.Settings
type obj = map[string]any

func Receiver(c settings) (obj, error) {
	for _, x := range [][2]string{{"cron_db_host", "[A-Za-z0-9_.:-]{1,253}"}, {"cron_db_name", "[A-Za-z0-9_$-]{1,64}"}, {"cron_db_user", "[A-Za-z0-9_.-]{1,32}"}, {"cron_table_prefix", "[A-Za-z0-9_]{0,48}"}} {
		if !regexp.MustCompile("^" + x[1] + "$").MatchString(c[x[0]]) {
			return nil, errors.New("invalid " + x[0])
		}
	}
	port, err := strconv.Atoi(c["cron_db_tcp"])
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("invalid cron DB TCP port")
	}
	if c["cron_db_password"] == "" || strings.ContainsAny(c["cron_db_password"], "\n\r\x00") {
		return nil, errors.New("cron DB needs a nonempty single-line monitoring password")
	}
	if c["cron_db_tls"] != "yes" && c["cron_db_tls"] != "no" {
		return nil, errors.New("choose verified TLS or a private DB connection")
	}
	var q []obj
	if err = json.Unmarshal([]byte(strings.ReplaceAll(queries, "TABLE_PREFIX_", c["cron_table_prefix"])), &q); err != nil {
		return nil, err
	}
	return obj{"driver": "mysql", "host": c["cron_db_host"], "port": port, "database": c["cron_db_name"], "username": c["cron_db_user"], "password": "${file:" + c["agent_root"] + "/cron-db-password}", "additional_params": obj{"timeout": "3s", "readTimeout": "4s", "writeTimeout": "3s", "tls": strconv.FormatBool(c["cron_db_tls"] == "yes")}, "collection_interval": "60s", "initial_delay": "1s", "timeout": "3s", "max_open_conn": 1, "queries": q}, nil
}
func identity(name string) (int, int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil || uid == 0 {
		return 0, 0, errors.New("select a non-root user for database preflight")
	}
	gid, err := strconv.Atoi(u.Gid)
	return uid, gid, err
}

// CronDefaults reads only non-secret connection hints as the Magento deployment user.
func CronDefaults(c settings) (settings, error) {
	path := filepath.Join(c["magento_root"], "app/etc/env.php")
	st, err := os.Stat(path)
	if os.IsNotExist(err) || err == nil && !st.Mode().IsRegular() {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, _, err = identity(c["user"]); err != nil {
		return nil, err
	}
	code := `$e=require $argv[1];$d=$e["db"]["connection"]["default"]??[];echo json_encode(["cron_db_host"=>$d["host"]??"","cron_db_name"=>$d["dbname"]??"","cron_table_prefix"=>$e["db"]["table_prefix"]??""]); `
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "runuser", "-u", c["user"], "--", "env", "OTEL_PHP_AUTOLOAD_ENABLED=false", c["php_bin"], "-r", code, "--", path).Output()
	if err != nil {
		return nil, errors.New("cannot read Magento DB location as deployment user")
	}
	var v map[string]string
	if err = json.Unmarshal(raw, &v); err != nil {
		return nil, errors.New("invalid Magento database location")
	}
	result := settings{}
	for _, k := range []string{"cron_db_host", "cron_db_name", "cron_table_prefix"} {
		value, ok := v[k]
		if !ok || strings.ContainsAny(value, "\x00\r\n\x1b") {
			return nil, errors.New("invalid Magento database location")
		}
		result[k] = value
	}
	host := result["cron_db_host"]
	if strings.HasPrefix(host, "/") {
		result["cron_db_host"] = "127.0.0.1"
	} else if h, p, err := net.SplitHostPort(host); err == nil {
		result["cron_db_host"], result["cron_db_tcp"] = h, p
	}
	return result, nil
}

func defaults(c settings, out io.Writer) error {
	v, err := CronDefaults(c)
	if err != nil {
		return err
	}
	for _, k := range []string{"cron_db_host", "cron_db_name", "cron_table_prefix", "cron_db_tcp"} {
		if s, ok := v[k]; ok {
			if _, err = fmt.Fprintf(out, "%s\x00%s\x00", k, s); err != nil {
				return err
			}
		}
	}
	return nil
}
func complete(data []byte) bool {
	found := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		var batch struct {
			Resources []struct {
				Scopes []struct {
					Metrics []struct {
						Name  string
						Gauge struct {
							Points []json.RawMessage `json:"dataPoints"`
						}
					} `json:"metrics"`
				} `json:"scopeMetrics"`
			} `json:"resourceMetrics"`
		}
		if json.Unmarshal([]byte(line), &batch) != nil {
			continue
		}
		for _, r := range batch.Resources {
			for _, s := range r.Scopes {
				for _, m := range s.Metrics {
					if len(m.Gauge.Points) > 0 {
						found[m.Name] = true
					}
				}
			}
		}
	}
	return found["magento.cron.sql.retained.jobs"] && found["magento.cron.sql.heartbeat"] && found["magento.cron.sql.observed"] &&
		found["magento.cron.sql.history.since"] && found["magento.cron.sql.history.ready"]
}
func cronProbe(ctx context.Context, c settings, out io.Writer) error {
	if c["cron_metrics"] != "yes" {
		return nil
	}
	uid, gid, err := identity(c["agent_user"])
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(c["state_root"], "cron-check-*")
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
	receiver, err := Receiver(c)
	if err != nil {
		return err
	}
	receiver["initial_delay"] = "1ms"
	receiver["collection_interval"] = "1h"
	output := filepath.Join(dir, "results")
	if err = os.Mkdir(output, 0700); err != nil {
		return err
	}
	if err = os.Chown(output, uid, gid); err != nil {
		return err
	}
	metrics := filepath.Join(output, "metrics.json")
	receiverName := "sql_query/magento_cron"
	config := obj{"receivers": obj{receiverName: receiver}, "exporters": obj{"file": obj{"path": metrics, "flush_interval": "100ms"}}, "service": obj{"telemetry": obj{"metrics": obj{"level": "none"}}, "pipelines": obj{"metrics": obj{"receivers": []string{receiverName}, "exporters": []string{"file"}}}}}
	path := filepath.Join(dir, "config.json")
	if err = hostconfig.JSON(path, config); err != nil {
		return err
	}
	if err = os.Chown(path, 0, gid); err != nil {
		return err
	}
	if err = os.Chmod(path, 0640); err != nil {
		return err
	}
	cmd := exec.Command("runuser", "-u", c["agent_user"], "--", filepath.Join(c["bin_dir"], "otelcol-contrib"), "--config="+path)
	p, err := start(cmd)
	if err != nil {
		return err
	}
	defer p.stop()
	if p.wait(ctx, time.Now().Add(8*time.Second), func() bool { b, err := os.ReadFile(metrics); return err == nil && complete(b) }) {
		fmt.Fprintln(out, "Cron SQL: read-only schedule snapshot received; heartbeat execution and 24h retention still require verification")
		return nil
	}
	reason := p.reason([][2]string{{"1045", "authentication rejected"}, {"1142", "SELECT permission denied"}, {"1049", "database not found"}, {"1146", "prefixed cron_schedule table not found"}, {"certificate", "TLS certificate verification failed"}, {"timeout", "connection/query timed out"}}, "no complete SQL snapshot received")
	return errors.New("Cron SQL: " + reason + ". Check monitoring credentials, DB address and table prefix")
}

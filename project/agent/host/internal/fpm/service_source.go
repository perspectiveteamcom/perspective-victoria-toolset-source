package fpm

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

func SnapshotEnvironment(path string) error {
	parent := filepath.Dir(path)
	if os.Geteuid() != 0 || filepath.Dir(parent) != "/run" || !strings.HasPrefix(filepath.Base(parent), "observability-env-") || filepath.Base(path) != "environment.json" {
		return errors.New("invalid private environment probe destination")
	}
	st, err := os.Lstat(parent)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 || st.Sys().(*syscall.Stat_t).Uid != 0 {
		return errors.New("private environment directory required")
	}
	env := map[string]string{}
	for _, e := range os.Environ() {
		k, v, _ := strings.Cut(e, "=")
		env[k] = v
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	return errors.Join(json.NewEncoder(f).Encode(env), f.Close())
}
func sourceCommand(program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, program, args...).Output()
	if err != nil {
		return "", errors.New("source service inspection failed: " + program)
	}
	return string(b), nil
}
func sourceEnvironment(directives []string) (env map[string]string, err error) {
	dir, err := os.MkdirTemp("/run", "observability-env-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "environment.json")
	name := filepath.Base(dir) + ".service"
	unit := filepath.Join("/run/systemd/system", name)
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(exe, "%\n\r") {
		return nil, errors.New("unsupported executable path for systemd probe")
	}
	text := "[Service]\nType=oneshot\nUMask=0077\nTimeoutStartSec=10\n" + strings.Join(directives, "\n") + "\nExecStart=" + hostconfig.Quoted(exe) + " snapshot-environment " + path + "\nStandardOutput=null\nStandardError=null\n"
	f, err := os.OpenFile(unit, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer func() {
		_, stop := sourceCommand("systemctl", "stop", name)
		remove := os.Remove(unit)
		_, reload := sourceCommand("systemctl", "daemon-reload")
		err = errors.Join(err, stop, remove, reload)
	}()
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	if _, err = sourceCommand("systemctl", "daemon-reload"); err != nil {
		return nil, err
	}
	if _, err = sourceCommand("systemctl", "start", name); err != nil {
		return nil, err
	}
	if err = hostconfig.Read(path, &env); err != nil {
		return nil, err
	}
	for _, k := range strings.Fields("NOTIFY_SOCKET INVOCATION_ID JOURNAL_STREAM SYSTEMD_EXEC_PID MAINPID LISTEN_PID LISTEN_FDS LISTEN_FDNAMES WATCHDOG_PID WATCHDOG_USEC MEMORY_PRESSURE_WATCH MEMORY_PRESSURE_WRITE") {
		delete(env, k)
	}
	for k, v := range env {
		if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(k) {
			return nil, errors.New("unsupported environment variable")
		}
		if _, err = iniValue(v); err != nil {
			return nil, err
		}
	}
	return env, nil
}
func sourceDirectives(raw string) (kept, environment, helpers []string, err error) {
	section, continuation := "", ""
	helpers = []string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			continuation += strings.TrimSuffix(line, "\\") + " "
			continue
		}
		line = continuation + line
		continuation = ""
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line[1 : len(line)-1]
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, nil, nil, errors.New("invalid systemd directive")
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if section == "Install" || section == "Unit" && (k == "Description" || k == "Documentation") || section == "Service" && slices.Contains(replacedKeys, k) {
			continue
		}
		if section == "Service" && (k == "ExecStartPost" || k == "ExecStopPost") {
			words, e := hostconfig.Words(v)
			if e != nil {
				return nil, nil, nil, e
			}
			if len(words) == 0 {
				continue
			}
			if len(words) == 5 && (words[0] == "/usr/lib/php/php-fpm-socket-helper" || words[0] == "-/usr/lib/php/php-fpm-socket-helper") && (words[1] == "install" || words[1] == "remove") && strings.HasPrefix(words[2], "/run/php/") && strings.HasPrefix(words[3], "/etc/php/") && regexp.MustCompile(`^[0-9]+$`).MatchString(words[4]) {
				helpers = append(helpers, k)
				continue
			}
		}
		if strings.Contains(v, "%") {
			return nil, nil, nil, errors.New("identity-dependent service specifier: " + k)
		}
		if section == "Service" && slices.Contains(environmentKeys, k) {
			environment = append(environment, k+"="+v)
			continue
		}
		if !(section == "Unit" && slices.Contains(unitKeys, k) || section == "Service" && (slices.Contains(serviceKeys, k) || regexp.MustCompile(`^Limit[A-Za-z]+$`).MatchString(k))) {
			return nil, nil, nil, errors.New("unknown source service directive: " + section + "." + k)
		}
		kept = append(kept, "["+section+"]", k+"="+v)
	}
	if continuation != "" {
		return nil, nil, nil, errors.New("incomplete systemd continuation")
	}
	return kept, environment, helpers, nil
}
func ServiceSource(c hostconfig.Settings, allowStopped bool) (map[string]any, []string, error) {
	svc := c["fpm_service"]
	start, err := property(svc, "ExecStart")
	if err != nil {
		return nil, nil, err
	}
	if err = ServiceCheck(c, c["fpm_config"], start, false); err != nil {
		return nil, nil, err
	}
	typ, err := property(svc, "Type")
	if err != nil || !slices.Contains([]string{"simple", "exec", "notify"}, typ) {
		return nil, nil, errors.New("unsupported source FPM type")
	}
	u, err := property(svc, "User")
	if err != nil || u != "" && u != "root" {
		return nil, nil, errors.New("source FPM requires a root master")
	}
	pid, err := property(svc, "MainPID")
	if err != nil {
		return nil, nil, err
	}
	if pid != "0" || !allowStopped {
		n, err := strconv.Atoi(pid)
		if err != nil || n < 2 || !same(filepath.Join("/proc", pid, "exe"), c["fpm_bin"]) {
			return nil, nil, errors.New("source FPM master identity changed")
		}
	}
	raw, err := sourceCommand("systemctl", "cat", svc)
	if err != nil {
		return nil, nil, err
	}
	kept, directives, helpers, err := sourceDirectives(raw)
	if err != nil {
		return nil, nil, err
	}
	env, err := sourceEnvironment(directives)
	if err != nil {
		return nil, nil, err
	}
	sha, err := hostconfig.LegacyDigest(env)
	if err != nil {
		return nil, nil, err
	}
	values := []string{}
	for k, v := range env {
		values = append(values, k+"="+v)
	}
	return map[string]any{"directives": strings.Join(kept, "\n"), "skipped_socket_helpers": helpers, "unit_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(raw))), "environment_sha256": sha}, values, nil
}

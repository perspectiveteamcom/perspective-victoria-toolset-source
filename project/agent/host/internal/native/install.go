package native

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// Install uses the configured agent root as its source. It only starts units when explicitly requested.
func Install(args []string, out io.Writer) (int, error) {
	f := flag.NewFlagSet("install-native", flag.ContinueOnError)
	start := f.Bool("start", false, "enable and start installed units")
	if err := f.Parse(args); err != nil {
		return 2, err
	}
	if f.NArg() != 0 {
		return 2, errors.New("usage: install-native [--start]")
	}
	if os.Geteuid() != 0 {
		return 1, errors.New("run as root")
	}
	exe, err := os.Executable()
	if err != nil {
		return 1, err
	}
	root := filepath.Dir(exe)
	data, err := os.ReadFile(filepath.Join(root, "deployment.json"))
	if err != nil {
		return 1, err
	}
	var config struct {
		AgentRoot string `json:"agent_root"`
	}
	if err = json.Unmarshal(data, &config); err != nil {
		return 1, err
	}
	expected, err := filepath.EvalSymlinks(config.AgentRoot)
	if err != nil || root != expected {
		return 1, errors.New("install this bundle into its configured agent_root first")
	}
	if err = installBinaries(filepath.Join(root, "bin"), "/usr/local/bin", out); err != nil {
		return 1, err
	}
	for _, name := range []string{"otelcol-contrib", "vmagent-prod"} {
		if _, err := exec.LookPath("/usr/local/bin/" + name); err != nil {
			return 1, err
		}
	}
	if _, err := user.Lookup("observability"); err != nil {
		var unknown user.UnknownUserError
		if !errors.As(err, &unknown) {
			return 1, err
		}
		if err = run("useradd", "--system", "--user-group", "--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", "observability"); err != nil {
			return 1, err
		}
	}
	group, err := user.LookupGroup("observability")
	if err != nil {
		return 1, err
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return 1, err
	}
	if err = bundleModes(root, gid); err != nil {
		return 1, err
	}
	units, err := filepath.Glob(filepath.Join(root, "systemd", "*.service"))
	if err != nil || len(units) == 0 {
		return 1, errors.New("no bundled systemd units")
	}
	for _, path := range units {
		if err = installFile(path, filepath.Join("/etc/systemd/system", filepath.Base(path)), 0644); err != nil {
			return 1, err
		}
	}
	if err = run("systemctl", "daemon-reload"); err != nil {
		return 1, err
	}
	if *start {
		for _, path := range units {
			if err = run("systemctl", "enable", "--now", filepath.Base(path)); err != nil {
				return 1, err
			}
		}
	}
	return 0, nil
}
func bundleModes(root string, gid int) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "php-runtime" && d.IsDir() {
			return filepath.SkipDir
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return fmt.Errorf("unexpected link or special file in bundle: %s", rel)
		}
		mode := os.FileMode(0640)
		switch {
		case d.IsDir(), strings.HasPrefix(rel, "gateways/") || (strings.HasPrefix(rel, "release-marker/linux-") && filepath.Base(rel) == "release-marker"), rel == "observability-agent", rel == "run-with-telemetry", rel == "setup.sh", rel == "install-native.sh":
			mode = 0755
		case rel == "php.env", rel == "php-fpm.conf", rel == "php-extensions.ini":
			mode = 0644
		}
		if err = os.Chown(path, 0, gid); err != nil {
			return err
		}
		return os.Chmod(path, mode)
	})
}

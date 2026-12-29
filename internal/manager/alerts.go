package manager

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"victoria/internal/checkout"
	"victoria/internal/grafana"
)

func RefreshAlerts(args []string) error {
	flags := flag.NewFlagSet("alerts", flag.ContinueOnError)
	bundle := flags.String("bundle", "", "existing project bundle directory")
	install := flags.Bool("install", false, "install rules for the given bundle")
	active := flags.Bool("active", false, "install rules for all active projects")
	restart := flags.Bool("restart", false, "restart central vmagent and Grafana after installing active rules")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 || (*active && (*bundle != "" || *install)) ||
		(!*active && (*bundle == "" || *restart)) {
		return errors.New("usage: observability alerts --bundle PATH [--install] | --active [--restart]")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	if !*active {
		return grafana.RefreshAlerts(root, *bundle, *install)
	}
	m := manager{root: root, state: filepath.Join(root, ".local", "manager")}
	compose, err := m.prepareCompose()
	if err != nil {
		return err
	}
	bundles := []string{}
	for _, file := range compose.files {
		dir := filepath.Dir(file)
		if filepath.Base(dir) != "central" || filepath.Base(file) != "compose.yaml" {
			continue
		}
		path := filepath.Dir(dir)
		if _, err := os.Stat(filepath.Join(path, "agent", "deployment.json")); err == nil {
			bundles = append(bundles, path)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if len(bundles) == 0 {
		return errors.New("no project bundles in the active central Compose file list")
	}
	for _, path := range bundles {
		if err := grafana.RefreshAlerts(root, path, true); err != nil {
			return fmt.Errorf("refresh alerts for %s: %w", path, err)
		}
	}
	if *restart {
		return run(compose.cmd("restart", "vmagent", "grafana-server"))
	}
	return nil
}

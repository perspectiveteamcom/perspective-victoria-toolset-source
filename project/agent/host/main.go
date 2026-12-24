package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/hypernode"
	"victoria/observability-agent/internal/inventory"
	"victoria/observability-agent/internal/journal"
	"victoria/observability-agent/internal/magento"
	"victoria/observability-agent/internal/metricsources"
	"victoria/observability-agent/internal/native"
	"victoria/observability-agent/internal/nginx"
	"victoria/observability-agent/internal/phpstage"
	"victoria/observability-agent/internal/provision"
	"victoria/observability-agent/internal/rabbitmq"
	"victoria/observability-agent/internal/setupupdate"
	"victoria/observability-agent/internal/sqlprobe"
	"victoria/observability-agent/internal/traceaudit"
	"victoria/observability-agent/internal/tracediag"
	"victoria/observability-agent/internal/uninstall"
	"victoria/observability-agent/internal/wizard"
)

const usage = `usage: observability-agent <command> [options]

  setup [--prepare | --finish | --cron-metrics | --check | --inventory | --recover]
  otel-distro | otel-extension-build | otel-sapi-stage | otel-launch-stage | otel-runtime-prepare [--help]
  recovery-report STATE
  install-native [--start]
  install-setup-update /path/to/existing/agent
  uninstall-plan [--project SLUG] [--settings FILE] [--format text|json]
  trace-audit INPUT [--against FILE] [--expect REGEX] [--external-parent ID]
  trace-diagnostics --project SLUG [--interval SECONDS]
  hypernode preflight --bundle DIR [--json]
  hypernode install --bundle DIR
  hypernode status --root DIR [--json]
  hypernode upgrade --bundle DIR
  hypernode rollback --root DIR`

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	var code int
	var err error
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Println(usage)
		return
	case "snapshot-environment":
		if len(args) != 2 {
			err = errors.New("private service probe requires output path")
		} else {
			err = fpm.SnapshotEnvironment(args[1])
		}
	case "setup":
		err = wizard.Setup(args[1:], os.Stdin, os.Stdout, os.Stderr)
	case "inventory":
		err = inventory.Run(args[1:], os.Stdout)
	case "diagnostics":
		if len(args) != 2 {
			err = errors.New("provide settings path")
		} else {
			var c hostconfig.Settings
			c, err = hostconfig.Load(args[1])
			if err == nil {
				wizard.New("", "", "", c, os.Stdin, os.Stdout, os.Stderr).Diagnostics()
			}
		}
	case "configure":
		if len(args) != 5 {
			err = errors.New("provide source, state, work and initial settings")
			break
		}
		var c hostconfig.Settings
		c, err = hostconfig.Load(args[4])
		if err == nil {
			err = wizard.New(args[1], args[2], args[3], c, os.Stdin, os.Stdout, os.Stderr).Configure()
		}
	case "provision":
		err = provision.Run(args[1:], os.Stdout)
	case "sql":
		err = sqlprobe.Run(args[1:], os.Stdout)
	case "settings":
		err = hostconfig.Run(args[1:], os.Stdin, os.Stdout)
	case "magento":
		err = magento.Run(args[1:], os.Stdout)
	case "metrics":
		err = metricsources.Run(args[1:], os.Stdout)
	case "fpm":
		err = fpm.Run(args[1:], os.Stdout, os.Stderr)
	case "rabbitmq":
		err = rabbitmq.Run(args[1:], os.Stdout)
	case "nginx":
		err = nginx.Run(args[1:], os.Stdout)
	case "journal":
		err = journal.Run(args[1:], os.Stdout)
	case "recovery-report":
		if len(args) != 2 {
			code, err = 2, errors.New("provide the project state directory")
		} else if err = journal.Report(args[1], os.Stdout); err != nil {
			code = 1
		}
	case "verify-worker-access":
		if len(args) != 2 {
			code, err = 2, errors.New("specify a runtime directory")
		} else if err = phpstage.CheckAccess(args[1]); err != nil {
			code = 1
		}
	case "otel-distro", "otel-extension-build", "otel-sapi-stage", "otel-launch-stage", "otel-runtime-prepare":
		code, err = phpstage.Run(args[0], args[1:], os.Stdout)
	case "install-setup-update":
		err = setupupdate.Run(args[1:], os.Stdout)
	case "install-native":
		code, err = native.Install(args[1:], os.Stdout)
	case "hypernode":
		code, err = hypernodeDispatch(args[1:], os.Stdout)
	case "uninstall-plan":
		code, err = uninstall.Run(args[1:], os.Stdout)
	case "trace-audit":
		code, err = traceaudit.Run(args[1:], os.Stdout)
	case "trace-diagnostics":
		code, err = tracediag.Run(args[1:], os.Stdout)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		if code == 0 {
			code = 1
		}
		if args[0] == "trace-diagnostics" {
			_ = json.NewEncoder(os.Stderr).Encode(map[string]any{"read_only": true, "error": err.Error()})
		} else {
			fmt.Fprintln(os.Stderr, args[0]+":", err)
		}
	}
	os.Exit(code)
}

// hypernodeDispatch routes `observability-agent hypernode <sub>`.
func hypernodeDispatch(args []string, out io.Writer) (int, error) {
	if len(args) == 0 {
		return 2, errors.New("usage: observability-agent hypernode preflight|install|status|upgrade|rollback")
	}
	sub, rest := args[0], args[1:]
	var err error
	switch sub {
	case "preflight":
		err = hypernode.Preflight(rest, out)
	case "install":
		err = hypernode.Install(rest, out)
	case "status":
		err = hypernode.Status(rest, out)
	case "upgrade":
		err = hypernode.Upgrade(rest, out)
	case "rollback":
		err = hypernode.Rollback(rest, out)
	default:
		return 2, errors.New("unknown hypernode subcommand: " + sub)
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

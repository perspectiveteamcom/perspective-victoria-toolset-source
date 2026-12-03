package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"victoria/internal/backup"
	"victoria/internal/delivery"
	"victoria/internal/deployment"
	"victoria/internal/grafana"
	"victoria/internal/imagelock"
	"victoria/internal/jaeger"
	"victoria/internal/manager"
	"victoria/internal/nativepkg"
	"victoria/internal/setupupdate"
	"victoria/internal/storefront"
	"victoria/internal/tenant"
)

var commands = map[string]func([]string) error{
	"smoke":                        delivery.Smoke,
	"check-storefront-traces":      storefront.Run,
	"init":                         tenant.Init,
	"package-setup-update":         setupupdate.Package,
	"tenant-auth":                  tenant.Register,
	"enable-log-stats":             tenant.LogStats,
	"enable-profile-routes":        tenant.Profiles,
	"enable-trace-metadata":        tenant.Metadata,
	"alerts":                       manager.RefreshAlerts,
	"dashboards":                   grafana.Run,
	"setup-jaeger":                 grafana.Upgrade,
	"render-project":               deployment.Project,
	"render-central":               deployment.Central,
	"render-shared-storefront":     deployment.RenderSharedStorefront,
	"render-shared-project-alerts": deployment.RenderSharedProjectAlerts,
	"render-shared-synthetic":      deployment.RenderSharedSynthetic,
	"package-native-binaries":      nativepkg.Run,
	"check-project":                delivery.Run,
	"prepare-jaeger":               jaeger.Run,
	"backup":                       backup.Run,
	"lock-images":                  imagelock.Run,
}

const usage = `usage: observability [--project SLUG | --check]
       observability <command> [options]

  backup -f FILE [-f FILE ...]    Create a cold Compose backup
  lock-images                    Record local image digests
  prepare-jaeger [--destination DIR]    Prepare the Jaeger UI
  init                             Initialize central credentials
  tenant-auth SLUG --account ID    Register tenant credentials
  enable-log-stats --project SLUG [--apply]    Preview or update log statistics routes
  enable-profile-routes            Add tenant-scoped profile routes
  enable-trace-metadata            Add trace metadata routes
  alerts --bundle PATH [--install] Render project Grafana rules
  alerts --active [--restart]       Refresh rules for all active projects
  dashboards                       Render, install or organize dashboards
  setup-jaeger                     Update Jaeger assets and central provisioning
  render-central                   Generate Compose and central provisioning
  render-shared-storefront BUNDLE [BUNDLE ...]    Build shared storefront probe config
  render-shared-project-alerts BUNDLE [BUNDLE ...]    Build shared project rule config
  render-shared-synthetic BUNDLE [BUNDLE ...]    Build shared browser and collector config
  render-project SLUG --config FILE    Generate a private project bundle
  package-native-binaries DEST     Extract checked Linux executables
  package-setup-update --output DIR [--architecture amd64|arm64]
  check-project --manifest FILE    Check recent tenant telemetry
  smoke --collector URL --backend URL    Send synthetic OTLP and verify readback and privacy
  check-storefront-traces --config FILE --output FILE    Verify storefront trace propagation`

func main() {
	if len(os.Args) < 2 || os.Args[1] == "--project" || os.Args[1] == "--check" {
		if err := manager.Run(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	name := os.Args[1]
	switch name {
	case "help", "-h", "--help":
		fmt.Println(usage)
		return
	}
	run, ok := commands[name]
	if !ok {
		fmt.Fprintln(os.Stderr, "unknown command:", name)
		os.Exit(2)
	}
	if err := run(os.Args[2:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		var status delivery.ExitStatus
		if errors.As(err, &status) {
			os.Exit(status.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

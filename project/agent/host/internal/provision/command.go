package provision

import (
	"errors"
	"io"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/release"
)

func Run(args []string, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("provide a provisioning operation and input")
	}
	action, args := args[0], args[1:]
	switch action {
	case "stage":
		if len(args) != 3 {
			return errors.New("provide source bundle, destination and settings")
		}
		c, err := hostconfig.Load(args[2])
		if err != nil {
			return err
		}
		return Stage(args[0], args[1], c)
	case "restore-agent":
		if len(args) != 3 {
			return errors.New("provide backup, target and published-file list")
		}
		return restore(args[0], args[1], args[2])
	case "release-check", "release-switch", "release-restore", "release-cli-idle":
		path := args[0]
		if action == "release-cli-idle" {
			if len(args) != 2 {
				return errors.New("provide settings and release plan")
			}
			path = args[1]
		}
		var p release.Plan
		if err := hostconfig.Read(path, &p); err != nil {
			return err
		}
		switch action {
		case "release-check":
			return p.Check(false)
		case "release-cli-idle":
			return p.Idle()
		default:
			return p.Switch(action == "release-restore")
		}
	}
	c, err := hostconfig.Load(args[0])
	if err != nil {
		return err
	}
	switch action {
	case "validate":
		return Validate(c)
	case "port-conflicts":
		if len(args) != 2 {
			return errors.New("provide preflight or install mode")
		}
		return conflicts(c, args[1] == "preflight", out)
	}
	return errors.New("unknown provisioning operation")
}

package phpstage

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type options struct {
	sapiConfig
	mode, archive, dest, verify, sapiPath, cliUser, phpize, phpConfig, donor string
}

func parse(mode string, args []string) (options, error) {
	exe, err := os.Executable()
	if err != nil {
		return options{}, err
	}
	dir := filepath.Dir(exe)
	o := options{mode: mode, donor: filepath.Join(dir, "run-with-telemetry")}
	o.ExtensionLock = filepath.Join(dir, "otel-extension.json")
	o.DistroLock = filepath.Join(dir, "otel-distro.json")
	f := flag.NewFlagSet(mode, flag.ContinueOnError)
	f.StringVar(&o.PHP.CLI, "php", "", "PHP CLI path")
	f.StringVar(&o.PHP.FPM, "fpm", "", "PHP-FPM path")
	f.StringVar(&o.dest, "destination", "", "new destination directory")
	if mode == "otel-distro" || mode == "otel-extension-build" || mode == "otel-runtime-prepare" {
		f.StringVar(&o.archive, "artifact", "", "checksum-pinned local archive")
	}
	if mode == "otel-distro" {
		f.StringVar(&o.verify, "verify-staged", "", "verify an existing staged distro")
		f.StringVar(&o.Worker, "verify-worker", "", "non-root worker")
		f.StringVar(&o.DistroLock, "lock", o.DistroLock, "distro lock JSON")
	}
	if mode == "otel-extension-build" || mode == "otel-runtime-prepare" {
		f.StringVar(&o.phpize, "phpize", "", "phpize path")
		f.StringVar(&o.phpConfig, "php-config", "", "php-config path")
	}
	if mode == "otel-sapi-stage" || mode == "otel-launch-stage" || mode == "otel-runtime-prepare" {
		if mode != "otel-runtime-prepare" {
			f.StringVar(&o.Runtime, "runtime", "", "staged runtime directory")
		}
		o.Sources = []sapiSource{{name: "cli"}, {name: "fpm"}}
		f.StringVar(&o.Worker, "worker", "", "FPM worker user")
		f.StringVar(&o.ReadGroup, "read-group", "", "worker read group")
		f.StringVar(&o.ConfigRoot, "config-root", "", "PHP configuration root")
		for i := range o.Sources {
			s := &o.Sources[i]
			f.StringVar(&s.main, s.name+"-main", "", "main ini file")
			f.StringVar(&s.scan, s.name+"-scan", "", "scan directory")
		}
		if mode == "otel-sapi-stage" {
			f.StringVar(&o.Kind, "runtime-kind", "distro", "distro or extension")
			f.StringVar(&o.verify, "verify-sapi", "", "verify existing private configuration")
			f.StringVar(&o.DistroLock, "lock", o.DistroLock, "distro lock JSON")
		} else {
			f.StringVar(&o.cliUser, "cli-user", "", "Magento CLI user")
		}
		if mode == "otel-launch-stage" {
			f.StringVar(&o.sapiPath, "sapi", "", "private PHP configuration directory")
			f.StringVar(&o.verify, "verify-launchers", "", "verify existing launchers")
		}
	}
	if err = f.Parse(args); err != nil {
		return o, err
	}
	if f.NArg() != 0 || o.PHP.CLI == "" || o.PHP.FPM == "" || (o.dest == "") == (o.verify == "") {
		return o, errors.New("provide --php, --fpm and exactly one destination or verification path")
	}
	if o.Sources != nil && (o.ConfigRoot == "" || o.Sources[0].scan == "" || o.Sources[1].scan == "") {
		return o, errors.New("provide --config-root, --cli-scan and --fpm-scan")
	}
	return o, nil
}
func (o options) execute() (object, error) {
	path := o.dest
	verify := o.verify != ""
	if verify {
		path = o.verify
	}
	switch o.mode {
	case "otel-distro":
		var l distroLock
		if err := readJSON(o.DistroLock, &l); err != nil {
			return nil, err
		}
		if verify {
			if o.archive != "" {
				return nil, errors.New("artifact cannot be combined with verification")
			}
			return verifyDistro(path, o.PHP, l, o.Worker)
		}
		if o.Worker != "" {
			return nil, errors.New("verify-worker requires verify-staged")
		}
		return stageDistro(o.archive, path, o.PHP, l)
	case "otel-sapi-stage":
		r, err := o.sapi(path, verify)
		if err != nil || verify {
			return r, err
		}
		return object{"staged": true, "activated": false, "source_effective_verified": false, "worker_access_verified": o.Worker != "", "destination": r["destination"]}, nil
	case "otel-launch-stage":
		if o.cliUser == "" || o.Worker == "" || o.ReadGroup == "" {
			return nil, errors.New("provide --worker, --read-group and --cli-user")
		}
		return o.launch(path, o.sapiPath, o.cliUser, o.donor, verify)
	case "otel-extension-build":
		var l extensionLock
		if err := readJSON(o.ExtensionLock, &l); err != nil {
			return nil, err
		}
		return buildExtension(o.archive, path, o.phpize, o.phpConfig, o.PHP, l)
	case "otel-runtime-prepare":
		return o.prepare()
	default:
		return nil, fmt.Errorf("unknown PHP stage %s", o.mode)
	}
}
func (o options) prepare() (object, error) {
	if o.Worker == "" || o.ReadGroup == "" || o.cliUser == "" {
		return nil, errors.New("provide --worker, --read-group and --cli-user")
	}
	root, err := destination(o.dest)
	if err != nil {
		return nil, err
	}
	if err = os.Mkdir(root, 0755); err != nil {
		return nil, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(root)
		}
	}()
	if err = os.Chmod(root, 0755); err != nil {
		return nil, err
	}
	var l extensionLock
	if err = readJSON(o.ExtensionLock, &l); err != nil {
		return nil, err
	}
	o.Runtime = filepath.Join(root, "extension")
	o.Kind = "extension"
	if _, err = buildExtension(o.archive, o.Runtime, o.phpize, o.phpConfig, o.PHP, l); err != nil {
		return nil, err
	}
	sapi := filepath.Join(root, "sapi")
	if _, err = o.sapi(sapi, false); err != nil {
		return nil, err
	}
	launch := filepath.Join(root, "launchers")
	if _, err = o.launch(launch, sapi, o.cliUser, o.donor, false); err != nil {
		return nil, err
	}
	complete = true
	return object{"prepared": true, "activated": false, "runtime": root, "cli_launcher": filepath.Join(launch, "run-cli"), "fpm_launcher": filepath.Join(launch, "run-fpm")}, nil
}
func Run(mode string, args []string, out io.Writer) (int, error) {
	o, err := parse(mode, args)
	if err != nil {
		return 2, err
	}
	r, err := o.execute()
	if err != nil {
		return 1, err
	}
	return 0, json.NewEncoder(out).Encode(r)
}

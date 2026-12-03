// Command package-release builds the complete operator distribution on a release builder.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"victoria/internal/checkout"
	"victoria/internal/releasebin"
)

var helpers = map[string]string{
	"observability-agent": "project/agent/host", "run-with-telemetry": "project/agent/launcher",
	"rum-gateway": "project/agent/rum-gateway", "profile-gateway": "project/agent/profile-gateway",
	"release-marker": "project/ci/release-marker", "alert-sink": "central/services/alert-sink",
}

func build(root, src, dest, arch string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	cmd := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", dest, ".")
	cmd.Dir = filepath.Join(root, src)
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0", "GOWORK=off", "GO111MODULE=on")
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
func digest(path string) (string, error) {
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()
	hash := sha256.New()
	_, err = io.Copy(hash, in)
	return fmt.Sprintf("%x", hash.Sum(nil)), err
}
func run() error {
	output := flag.String("output", "dist", "new directory for Linux release archives")
	runtimeOnly := flag.Bool("runtime-only", false, "build an archive for an existing setup checkout")
	flag.Parse()
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	dest, err := filepath.Abs(*output)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return fmt.Errorf("choose a new release output directory: %s", dest)
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".release-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	common := filepath.Join(stage, "common")
	if err = assets(root, common, *runtimeOnly); err != nil {
		return err
	}
	manifest := map[string]string{}
	for _, arch := range releasebin.Architectures {
		for name, src := range helpers {
			rel := releasebin.Path(name, arch)
			path := filepath.Join(common, "libexec", rel)
			if err = build(root, src, path, arch); err != nil {
				return err
			}
			manifest[rel], err = digest(path)
			if err != nil {
				return err
			}
		}
		for _, name := range []string{"observability", "check-php"} {
			if err = build(root, filepath.Join("cmd", name), filepath.Join(stage, arch, name), arch); err != nil {
				return err
			}
		}
	}
	b, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(common, "libexec", "manifest.json"), append(b, '\n'), 0644); err != nil {
		return err
	}
	out := filepath.Join(stage, "dist")
	if err = os.Mkdir(out, 0755); err != nil {
		return err
	}
	prefix := "observability-linux-"
	if *runtimeOnly {
		prefix = "observability-runtime-linux-"
	}
	var sums string
	for _, arch := range releasebin.Architectures {
		name := prefix + arch + ".tar.gz"
		path := filepath.Join(out, name)
		if err = archive(path, common, filepath.Join(stage, arch)); err != nil {
			return err
		}
		sum, err := digest(path)
		if err != nil {
			return err
		}
		sums += fmt.Sprintf("%s  %s\n", sum, name)
	}
	if err = os.WriteFile(filepath.Join(out, "SHA256SUMS"), []byte(sums), 0644); err != nil {
		return err
	}
	if err = os.Rename(out, dest); err != nil {
		return err
	}
	fmt.Println(dest)
	return nil
}
func main() {
	if err := run(); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

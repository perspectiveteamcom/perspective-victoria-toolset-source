// Package setupupdate creates file-only updates for inactive project installers.
package setupupdate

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
	"runtime"
	"strings"

	"victoria/internal/checkout"
	"victoria/internal/releasebin"
)

func checksum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

func Package(args []string) error {
	fs := flag.NewFlagSet("package-setup-update", flag.ContinueOnError)
	dest := fs.String("output", "", "new output directory")
	arch := fs.String("architecture", runtime.GOARCH, "target Linux architecture")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dest == "" || fs.NArg() != 0 {
		return errors.New("specify --output DIR")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(*dest)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(dir)
		}
	}()
	for _, program := range []string{"observability-agent", "run-with-telemetry", "rum-gateway", "profile-gateway"} {
		if err = releasebin.Copy(root, program, filepath.Join(dir, program), *arch); err != nil {
			return err
		}
	}
	guide := "Verify the archive checksum, extract it, then run from the extracted directory:\n\n    sudo ./observability-agent install-setup-update /path/to/existing/agent\n\nThe updater verifies checksums, locks the installer, checks pending deployments and keeps a backup beside the target files.\n"
	if err = os.WriteFile(filepath.Join(dir, "README.md"), []byte(guide), 0644); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var sums strings.Builder
	for _, entry := range entries {
		sum, err := checksum(filepath.Join(dir, entry.Name()))
		if err != nil {
			return err
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum, entry.Name())
	}
	if err = os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums.String()), 0600); err != nil {
		return err
	}
	archive := dir + ".tar.gz"
	f, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if !complete {
			os.Remove(archive)
		}
	}()
	cmd := exec.Command("tar", "-czf", "-", "-C", filepath.Dir(dir), "--", filepath.Base(dir))
	cmd.Stdout = f
	cmd.Stderr = os.Stderr
	if err = errors.Join(cmd.Run(), f.Close()); err != nil {
		return err
	}
	sum, err := checksum(archive)
	if err != nil {
		return err
	}
	sidecar, err := os.OpenFile(archive+".sha256", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(sidecar, "%s  %s\n", sum, filepath.Base(archive))
	if err = errors.Join(err, sidecar.Close()); err != nil {
		os.Remove(archive + ".sha256")
		return err
	}
	complete = true
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"archive": archive, "sha256": sum, "services_changed": false})
}

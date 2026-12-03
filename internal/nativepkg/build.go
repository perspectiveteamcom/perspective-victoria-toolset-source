// Package nativepkg extracts the selected Linux agents from reviewed container images.
package nativepkg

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
	"strings"
	"syscall"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
)

type imageInfo struct {
	ID           string `json:"Id"`
	Architecture string
	RepoDigests  []string
	Config       struct{ Entrypoint []string }
}
type record struct {
	Component string   `json:"component"`
	Image     string   `json:"image"`
	ID        string   `json:"image_id"`
	Digests   []string `json:"digests"`
	Binary    string   `json:"binary"`
	SHA256    string   `json:"sha256"`
	Arch      string   `json:"architecture"`
}

func Run(args []string) error {
	f := flag.NewFlagSet("package-native-binaries", flag.ContinueOnError)
	arch := f.String("architecture", "amd64", "amd64 or arm64")
	exporters := f.Bool("with-exporters", false, "include infrastructure exporters")
	pull := f.Bool("pull", false, "pull images for the selected Linux architecture")
	dest := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		dest = args[0]
		args = args[1:]
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if dest == "" && f.NArg() == 1 {
		dest = f.Arg(0)
	} else if f.NArg() != 0 {
		return errors.New("expected one destination")
	}
	if dest == "" || (*arch != "amd64" && *arch != "arm64") {
		return errors.New("provide a destination and linux architecture (amd64 or arm64)")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	return Build(root, dest, *arch, *exporters, *pull)
}
func Build(root, dest, arch string, exporters, pull bool) error {
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	d, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer d.Close()
	if err = syscall.Flock(int(d.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if _, err = os.Lstat(dest); err == nil {
		return errors.New("destination exists; refusing to overwrite")
	} else if !os.IsNotExist(err) {
		return err
	}
	cfg, err := configfile.Read(filepath.Join(root, "config/service-templates.yaml"))
	if err != nil {
		return err
	}
	services, _ := cfg["services"].(configfile.Object)
	stage, err := os.MkdirTemp(parent, ".native-package-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	components := []string{"collector", "vmagent"}
	if exporters {
		components = append(components, "node-exporter", "redis-exporter", "mysql-exporter", "fpm-exporter", "opensearch-exporter", "blackbox")
	}
	var manifest []record
	var checks strings.Builder
	for _, name := range components {
		s, _ := services[name].(configfile.Object)
		image, _ := s["image"].(string)
		if image == "" {
			return fmt.Errorf("missing image for %s", name)
		}
		if pull {
			if err = docker("pull", "--platform", "linux/"+arch, image); err != nil {
				return err
			}
		}
		data, err := dockerOutput("image", "inspect", image)
		if err != nil {
			return err
		}
		var info []imageInfo
		if err = json.Unmarshal(data, &info); err != nil {
			return err
		}
		if len(info) != 1 || info[0].Architecture != arch {
			return fmt.Errorf("wrong architecture for %s; pull linux/%s", image, arch)
		}
		img := info[0]
		if img.ID == "" || len(img.Config.Entrypoint) == 0 {
			return fmt.Errorf("invalid entrypoint for %s", image)
		}
		source := img.Config.Entrypoint[0]
		binary := filepath.Base(source)
		if !filepath.IsLocal(binary) || binary == "." {
			return errors.New("invalid entrypoint filename")
		}
		path := filepath.Join(stage, binary)
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return fmt.Errorf("duplicate binary %s", binary)
		}
		if err = extract(img.ID, source, path); err != nil {
			return err
		}
		hash, err := digest(path)
		if err != nil {
			return err
		}
		if img.RepoDigests == nil {
			img.RepoDigests = []string{}
		}
		manifest = append(manifest, record{name, image, img.ID, img.RepoDigests, binary, hash, arch})
		fmt.Fprintf(&checks, "%s  %s\n", hash, binary)
	}
	if err = os.WriteFile(filepath.Join(stage, "SHA256SUMS"), []byte(checks.String()), 0644); err != nil {
		return err
	}
	if err = configfile.JSON(filepath.Join(stage, "manifest.json"), manifest, 0644); err != nil {
		return err
	}
	if err = os.Rename(stage, dest); err != nil {
		return err
	}
	fmt.Println("Prepared", len(manifest), "binaries with image provenance and SHA256SUMS in", dest)
	return nil
}
func dockerOutput(args ...string) ([]byte, error) {
	cmd := exec.Command("docker", args...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}
func docker(args ...string) error {
	cmd := exec.Command("docker", args...)
	cmd.Stderr, cmd.Stdout = os.Stderr, os.Stdout
	return cmd.Run()
}
func extract(id, source, dest string) (err error) {
	output, err := dockerOutput("create", "--network", "none", id)
	if err != nil {
		return err
	}
	container := strings.TrimSpace(string(output))
	if container == "" {
		return errors.New("docker create returned no container")
	}
	defer func() { _, cleanup := dockerOutput("rm", container); err = errors.Join(err, cleanup) }()
	if err = docker("cp", container+":"+source, dest); err != nil {
		return err
	}
	st, err := os.Lstat(dest)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("expected an executable file")
	}
	return os.Chmod(dest, 0755)
}
func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

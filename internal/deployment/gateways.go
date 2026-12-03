package deployment

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"victoria/internal/releasebin"
)

func (b bundle) binaryContext(name string) error {
	dir := filepath.Join("agent", name)
	if err := b.copy(filepath.Join("libexec", name, "Dockerfile"), filepath.Join(dir, "Dockerfile"), 0644); err != nil {
		return err
	}
	for _, arch := range releasebin.Architectures {
		dest := filepath.Join(b.stage, "agent", releasebin.Path(name, arch))
		if err := releasebin.Copy(b.root, name, dest, arch); err != nil {
			return err
		}
	}
	return nil
}

func (b bundle) gateways() error {
	for _, g := range []struct{ feature, name string }{{"rum", "rum-gateway"}, {"profiles", "profile-gateway"}} {
		if !b.Has(g.feature) {
			continue
		}
		if b.Runtime == "native" || b.Runtime == "hypernode" {
			if err := b.copyNative(g.name, filepath.Join("gateways", g.name)); err != nil {
				return err
			}
		} else if err := b.binaryContext(g.name); err != nil {
			return err
		}
	}
	return nil
}

// Content-addressed tags allow a regenerated StatefulSet to roll out changed gateways.
func (b bundle) gatewayImage(name string) (string, error) {
	dir := filepath.Join(b.stage, "agent", name)
	files := []string{"Dockerfile"}
	for _, arch := range releasebin.Architectures {
		files = append(files, filepath.Join("linux-"+arch, name))
	}
	hash := sha256.New()
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(hash, "%s\x00%d\x00", f, len(data))
		hash.Write(data)
	}
	prefix := strings.TrimSuffix(b.GatewayRegistry, "/")
	if prefix == "" {
		return "", errors.New("gateway registry prefix is empty")
	}
	return fmt.Sprintf("%s/%s:%x", prefix, name, hash.Sum(nil)[:8]), nil
}

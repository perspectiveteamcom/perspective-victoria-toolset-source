package deployment

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (b bundle) native() error {
	if err := b.file("agent/agent.env", envText(b.gatewayEnv(), "%s=%s\n"), 0600); err != nil {
		return err
	}
	if err := b.copyNative("observability-agent", "observability-agent"); err != nil {
		return err
	}
	if err := b.copyNative("run-with-telemetry", "run-with-telemetry"); err != nil {
		return err
	}
	if b.Binaries != "" {
		if err := b.binaries(); err != nil {
			return err
		}
	}
	if err := b.nativeTemplates(); err != nil {
		return err
	}
	return b.agentDocs()
}
func (b bundle) nativeTemplates() error {
	repl := strings.NewReplacer("{{.Slug}}", b.Slug, "{{.AgentRoot}}", b.AgentRoot, "{{.Endpoint}}", strings.TrimRight(b.Endpoint, "/"), "{{.State}}", b.state())
	return fs.WalkDir(templates, "templates/native", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(path, "templates/native/")
		name := d.Name()
		if strings.HasPrefix(rel, "exporters/") && !b.Has("infrastructure") {
			return nil
		}
		if name == "profiles.service" && !b.Has("profiles") || name == "rum.service" && !b.Has("rum") {
			return nil
		}
		if strings.HasSuffix(name, ".service") {
			rel = filepath.Join(filepath.Dir(rel), "observability-"+b.Slug+"-"+name)
		}
		data, err := templates.ReadFile(path)
		if err != nil {
			return err
		}
		return b.file("agent/"+rel, repl.Replace(string(data)), 0600)
	})
}
func (b bundle) binaries() error {
	raw, err := os.ReadFile(filepath.Join(b.Binaries, "manifest.json"))
	if err != nil {
		return err
	}
	var records []object
	if err = json.Unmarshal(raw, &records); err != nil {
		return err
	}
	required := []string{"collector", "vmagent"}
	if b.Has("infrastructure") {
		required = append(required, "node-exporter", "redis-exporter", "mysql-exporter", "fpm-exporter", "opensearch-exporter", "blackbox")
	}
	dest := filepath.Join(b.stage, "agent/bin")
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	var checksums strings.Builder
	var selected []object
	seen := map[string]bool{}
	for _, r := range records {
		component, _ := r["component"].(string)
		if !slices.Contains(required, component) {
			continue
		}
		name, _ := r["binary"].(string)
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			return errors.New("invalid binary name")
		}
		hash, err := copyBinary(filepath.Join(b.Binaries, name), filepath.Join(dest, name))
		if err != nil {
			return err
		}
		if hash != r["sha256"] {
			return fmt.Errorf("native binary checksum mismatch for %s", name)
		}
		seen[component] = true
		selected = append(selected, r)
		fmt.Fprintf(&checksums, "%s  %s\n", hash, name)
	}
	if len(seen) != len(required) {
		return errors.New("native package is missing selected components")
	}
	if err = b.json("agent/bin/manifest.json", selected); err != nil {
		return err
	}
	return b.file("agent/bin/SHA256SUMS", checksums.String(), 0600)
}
func copyBinary(from, to string) (string, error) {
	in, err := os.Open(from)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, hash), in)
	return fmt.Sprintf("%x", hash.Sum(nil)), errors.Join(err, out.Close())
}

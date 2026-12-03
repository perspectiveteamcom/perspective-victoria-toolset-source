// Package hypernode implements the app-user lifecycle for Hypernode project
// bundles: preflight, install, status, upgrade and rollback. It is a separate
// module from internal/native, which assumes root and systemd. Hypernode runs
// everything as the app user through Supervisor, so this module never touches
// system paths, packages or unit files.
package hypernode

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Settings are the fields this module needs from agent/deployment.json.
// Unknown fields are ignored; the full file stays on disk untouched.
type Settings struct {
	Project     string   `json:"project"`
	Environment string   `json:"environment"`
	Node        string   `json:"node"`
	Runtime     string   `json:"runtime"`
	AgentRoot   string   `json:"agent_root"`
	MagentoRoot string   `json:"magento_root"`
	Features    []string `json:"features"`
}

func LoadSettings(dir string) (Settings, error) {
	var s Settings
	data, err := os.ReadFile(filepath.Join(dir, "deployment.json"))
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	if s.Runtime != "hypernode" {
		return s, errors.New("bundle is not for the hypernode runtime")
	}
	if s.Project == "" || s.AgentRoot == "" || s.Node == "" {
		return s, errors.New("bundle metadata is missing project, agent_root or node identity")
	}
	return s, nil
}

// Program returns the Supervisor program name for a component.
func Program(slug, component string) string {
	return "observability-" + slug + "-" + component
}

// Components lists the Supervisor components this bundle may own, in a
// stable order. The boolean reports whether the feature requested it.
func Components(features []string) map[string]bool {
	has := func(name string) bool {
		for _, f := range features {
			if f == name {
				return true
			}
		}
		return false
	}
	return map[string]bool{"collector": true, "vmagent": true, "rum-gateway": has("rum"), "profile-gateway": has("profiles")}
}

// verifySHA256SUMS checks every listed file inside dir and returns the
// verified names. Missing sums file is not an error (older bundles) but a
// mismatched or missing listed file is.
func verifySHA256SUMS(dir string) ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		parts := strings.Fields(line)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid SHA256SUMS line %q", line)
		}
		sum, name := parts[0], parts[1]
		if !filepath.IsLocal(name) {
			return nil, fmt.Errorf("invalid checksum path %q", name)
		}
		data, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		_, err = io.Copy(h, data)
		data.Close()
		if err != nil {
			return nil, err
		}
		if hex.EncodeToString(h.Sum(nil)) != sum {
			return nil, fmt.Errorf("checksum mismatch for %s", name)
		}
		names = append(names, name)
	}
	return names, nil
}

// BundleChecksum summarises the bundle identity for release bookkeeping.
func BundleChecksum(dir string) (string, error) {
	hash := sha256.New()
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%s\x00", rel)
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(hash, in)
		return errors.Join(err, in.Close())
	})
	return hex.EncodeToString(hash.Sum(nil)), err
}

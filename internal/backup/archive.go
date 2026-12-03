package backup

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type volumeRecord struct {
	Name    string `json:"name"`
	Archive string `json:"archive"`
	Bytes   int64  `json:"bytes"`
	SHA256  string `json:"sha256"`
}

// Stream stdout to a private file on the host so Docker never needs a
// writable bind mount of the backup directory. Hash the exact bytes saved.
func archive(path string, cmd *exec.Cmd) (int64, string, error) {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, "", err
	}
	hash := sha256.New()
	cmd.Stdout, cmd.Stderr = io.MultiWriter(out, hash), os.Stderr
	err = errors.Join(cmd.Run(), out.Close())
	if err != nil {
		return 0, "", err
	}
	stat, err := os.Stat(path)
	if err != nil {
		return 0, "", err
	}
	return stat.Size(), fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func archiveVolume(ctx context.Context, dest, name string) (volumeRecord, error) {
	filename := name + ".tar.gz"
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "--network", "none", "-v", name+":/source:ro", "python:3.12.12-alpine3.22", "tar", "czf", "-", "-C", "/source", ".")
	size, hash, err := archive(filepath.Join(dest, filename), cmd)
	return volumeRecord{name, filename, size, hash}, err
}

func configuration(ctx context.Context, root, dest string, files []string) (string, error) {
	paths := []string{".env", "secrets", "config", "central", "project", "tools", "tests", "examples", "projects", ".local/instance", "observability", "check-php", "libexec", "docs", "README.md", "images.lock.json", "cmd", "internal", "go.mod", "go.sum"}
	paths = append(paths, files...)
	matches, err := filepath.Glob(filepath.Join(root, "compose*.yaml"))
	if err != nil {
		return "", err
	}
	paths = append(paths, matches...)
	args := []string{"-czf", "-", "--exclude=node_modules", "--exclude=__pycache__", "--exclude=test-results", "--"}
	included := map[string]bool{}
	for _, path := range paths {
		if filepath.IsAbs(path) {
			path, err = filepath.Rel(root, path)
			if err != nil {
				return "", err
			}
		}
		if _, err := os.Stat(filepath.Join(root, path)); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return "", err
		}
		covered := false
		for parent := range included {
			if path == parent || strings.HasPrefix(path, parent+string(os.PathSeparator)) {
				covered = true
				break
			}
		}
		if !covered {
			included[path] = true
			args = append(args, path)
		}
	}
	cmd := exec.CommandContext(ctx, "tar", args...)
	cmd.Dir = root
	_, digest, err := archive(filepath.Join(dest, "configuration.tar.gz"), cmd)
	return digest, err
}

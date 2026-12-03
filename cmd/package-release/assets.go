package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Read only tracked release assets. A build checkout can also contain
// local tenants, credentials, generated provisioning and node_modules.
func assets(root, dest string, runtimeOnly bool) error {
	patterns := []string{
		"central/jaeger/compat.js", "central/jaeger/flamegraph.js", "central/jaeger/flamegraph.json",
		"central/jaeger/large-traces.json", "central/jaeger/releases.json", "central/viewers",
		"project/php", "project/nginx", "project/agent/php-environment.md",
		"tools/browser/Dockerfile.synthetic", "tools/browser/package.json",
		"tools/browser/package-lock.json", "tools/browser/synthetic.mjs", "tests/php",
	}
	if !runtimeOnly {
		patterns = append(patterns,
			".env.sample", "README.md", "compose*.yaml", "images.lock.json", "examples",
			"config", ":(exclude)config/projects/**", ":(exclude)config/grafana-central/**",
			"central/jaeger", "central/nginx", "docs", "tools/browser",
		)
	}
	cmd := exec.Command("git", append([]string{"ls-files", "-z", "--"}, patterns...)...)
	cmd.Dir = root
	data, err := cmd.Output()
	if err != nil {
		return err
	}
	paths := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("no tracked runtime inputs")
	}
	for _, name := range []string{"alert-sink", "release-marker", "rum-gateway", "profile-gateway"} {
		paths = append(paths, filepath.Join("libexec", name, "Dockerfile"))
	}
	for _, name := range paths {
		source := filepath.Join(root, name)
		target := filepath.Join(dest, name)
		st, err := os.Lstat(source)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("expected regular release asset: %s", name)
		}
		b, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if err = os.WriteFile(target, b, 0644); err != nil {
			return err
		}
	}
	return nil
}

func archive(path string, trees ...string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, tree := range trees {
		err = filepath.WalkDir(tree, func(path string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				return nil
			}
			info, e := d.Info()
			if e != nil {
				return e
			}
			rel, e := filepath.Rel(tree, path)
			if e != nil {
				return e
			}
			header := tar.Header{Name: filepath.ToSlash(rel), Mode: int64(info.Mode().Perm()), Size: info.Size(), Typeflag: tar.TypeReg}
			if e = tw.WriteHeader(&header); e != nil {
				return e
			}
			in, e := os.Open(path)
			if e != nil {
				return e
			}
			_, e = io.Copy(tw, in)
			return errors.Join(e, in.Close())
		})
		if err != nil {
			break
		}
	}
	return errors.Join(err, tw.Close(), gz.Close(), f.Close())
}

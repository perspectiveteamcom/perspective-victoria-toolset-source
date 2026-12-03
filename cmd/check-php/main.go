// Command check-php runs PHP syntax and application contracts against external Composer checkouts.
package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
)

//go:embed lint.php
var lint string

//go:embed contract.php
var contract string

func docker(args ...string) ([]byte, error) {
	b, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("docker %s: %w: %s", args[0], err, b)
	}
	return b, nil
}

var versions = strings.Fields("7.4 8.0 8.1 8.2 8.3 8.4 8.5")

type modules struct {
	source, base, root string
	onlyBase           bool
	inputs             map[string]string
	basePHP, otelPHP   any
}

func (m *modules) check() error {
	names := []string{m.base}
	if !m.onlyBase {
		names = append(names, filepath.Join(m.source, "module-observability-otel"), filepath.Join(m.source, "module-observability-compat"))
	}
	for i, dir := range names {
		b, err := os.ReadFile(filepath.Join(dir, "composer.json"))
		if err != nil {
			return err
		}
		var v struct {
			Name    string
			Require map[string]any
		}
		if err = json.Unmarshal(b, &v); err != nil {
			return err
		}
		if i == 0 {
			if v.Name != "perspective/module-observability" {
				return errors.New("unexpected Composer base module")
			}
			m.basePHP = v.Require["php"]
		}
		if i == 1 {
			m.otelPHP = v.Require["php"]
		}
	}
	m.inputs = map[string]string{}
	return filepath.WalkDir(m.base, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !slices.Contains([]string{".php", ".phtml", ".json", ".xml"}, filepath.Ext(path)) {
			return nil
		}
		b, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(m.base, path)
		if e != nil {
			return e
		}
		m.inputs[rel] = fmt.Sprintf("%x", sha256.Sum256(b))
		return nil
	})
}
func (m modules) run(version string) (map[string]any, error) {
	image := "php:" + version + "-cli"
	info, err := docker("image", "inspect", image)
	if err != nil {
		if _, err = docker("pull", image); err != nil {
			return nil, err
		}
		info, err = docker("image", "inspect", image)
		if err != nil {
			return nil, err
		}
	}
	var images []struct {
		ID          string
		RepoDigests []string
	}
	if err = json.Unmarshal(info, &images); err != nil || len(images) != 1 {
		return nil, errors.New("invalid Docker image metadata")
	}
	dest := "/modules"
	if m.onlyBase {
		dest += "/module-observability"
	}
	prefix := []string{"run", "--rm", "--network", "none", "--read-only", "--tmpfs", "/tmp:rw,size=16m,mode=1777", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--mount", "type=bind,src=" + filepath.Join(m.root, "tests/php") + ",dst=/source/tests/php,readonly", "--mount", "type=bind,src=" + m.source + ",dst=" + dest + ",readonly", "-e", "OBSERVABILITY_MODULES=/modules", image, "php", "-n", "-r"}
	mod := []string{"module-observability"}
	contracts := []string{"base-module", "profiler-contract"}
	if !m.onlyBase {
		mod = append(mod, "module-observability-compat")
		contracts = append(contracts, "compat-contract", "compat-transport-contract")
		if version != "7.4" {
			mod = append(mod, "module-observability-otel")
			contracts = append(contracts, "hook-contract", "instrumentation-contract", "heartbeat-contract")
		}
	}
	for _, v := range [][2]string{{"Runtime.php", "runtime-bootstrap"}, {"Model/CronRetention.php", "base-heartbeat"}} {
		if _, err := os.Stat(filepath.Join(m.base, v[0])); err == nil {
			contracts = append(contracts, v[1])
		}
	}
	args := []string{strings.TrimPrefix(lint, "<?php"), "--"}
	for _, n := range mod {
		args = append(args, "/modules/"+n)
	}
	data, err := docker(append(prefix, args...)...)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err = json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	for _, n := range contracts {
		data, err = docker(append(prefix, strings.TrimPrefix(contract, "<?php"), "--", "/source/tests/php/"+n+".php")...)
		if err != nil {
			return nil, err
		}
		fmt.Print(string(data))
	}
	result["image"], result["image_id"], result["digests"] = image, images[0].ID, images[0].RepoDigests
	result["modules"], result["contracts"], result["base_inputs"] = mod, contracts, m.inputs
	result["base_dependency_php_constraint"], result["otel_dependency_php_constraint"], result["runtime_dependencies_checked"] = m.basePHP, m.otelPHP, false
	fmt.Printf("PASS PHP %v: %v files\n", result["php"], result["files"])
	return result, nil
}
func check(args []string) error {
	f := flag.NewFlagSet("check-php", flag.ContinueOnError)
	src := f.String("modules-dir", os.Getenv("OBSERVABILITY_MODULES"), "external Composer packages")
	base := f.String("base-module", "", "independent base module checkout")
	matrix := f.String("versions", "", "comma-separated PHP versions")
	report := f.String("report", "", "optional report file")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *src == "" && *base == "" {
		return errors.New("supply --modules-dir or --base-module")
	}
	m := modules{onlyBase: *base != ""}
	if m.onlyBase {
		src = base
	}
	var err error
	m.source, err = filepath.Abs(*src)
	if err != nil {
		return err
	}
	m.base = m.source
	if !m.onlyBase {
		m.base = filepath.Join(m.source, "module-observability")
	}
	m.root, err = checkout.Root()
	if err != nil {
		return err
	}
	if err = m.check(); err != nil {
		return err
	}
	selected := slices.Clone(versions)
	if *matrix != "" {
		selected = strings.FieldsFunc(*matrix, func(r rune) bool { return r == ',' || r == ' ' })
	} else if !m.onlyBase {
		selected = slices.Delete(selected, 1, 2)
	}
	results := []map[string]any{}
	for _, v := range selected {
		if !slices.Contains(versions, v) {
			return errors.New("unsupported PHP version")
		}
		r, err := m.run(v)
		if err != nil {
			return err
		}
		results = append(results, r)
	}
	if *report != "" {
		b, err := json.MarshalIndent(results, "", "  ")
		if err != nil {
			return err
		}
		return configfile.Write(*report, append(b, '\n'), 0600)
	}
	return nil
}
func main() {
	if err := check(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

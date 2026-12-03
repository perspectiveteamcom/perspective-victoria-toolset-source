package backup

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"victoria/internal/checkout"
)

type imageRecord struct {
	Reference string   `json:"reference"`
	ID        string   `json:"id"`
	Digests   []string `json:"repo_digests"`
}

type manifest struct {
	Created       float64                    `json:"created_at"`
	Project       string                     `json:"project"`
	Files         []string                   `json:"compose_files"`
	Services      []string                   `json:"services"`
	Volumes       []volumeRecord             `json:"volumes"`
	Complete      bool                       `json:"complete"`
	Images        map[string]imageRecord     `json:"images"`
	Profile       map[string]json.RawMessage `json:"profile_backend,omitempty"`
	Configuration string                     `json:"configuration_sha256,omitempty"`
}

func (m manifest) save(dest string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dest, "manifest.json"), append(data, '\n'), 0600)
}

func Run(args []string) error {
	var files []string
	flags := flag.NewFlagSet("backup", flag.ContinueOnError)
	add := func(s string) error { files = append(files, s); return nil }
	flags.Func("f", "Compose file (repeatable)", add)
	flags.Func("compose-file", "Compose file (repeatable)", add)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if len(files) == 0 || flags.NArg() != 0 {
		return errors.New("usage: observability backup -f COMPOSE_FILE [-f COMPOSE_FILE ...]")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	compose := []string{"compose"}
	for i, path := range files {
		path, err = filepath.Abs(path)
		if err != nil {
			return err
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		stat, statErr := os.Stat(path)
		if err != nil || !filepath.IsLocal(rel) || statErr != nil || !stat.Mode().IsRegular() {
			return fmt.Errorf("compose file must exist inside this checkout: %s", path)
		}
		files[i] = path
		compose = append(compose, "-f", path)
	}
	d, err := discover(compose)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	parent := filepath.Join(root, "backups")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	dest := filepath.Join(parent, now.Format("20060102T150405Z")+"-"+d.config.Name)
	if err := os.Mkdir(dest, 0700); err != nil {
		return err
	}
	m := manifest{Created: float64(now.UnixNano()) / 1e9, Project: d.config.Name, Files: files, Services: d.services, Volumes: []volumeRecord{}, Images: d.images}
	if slices.Contains(d.services, "pyroscope") {
		m.Profile = make(map[string]json.RawMessage)
		for _, key := range []string{"command", "environment", "working_dir"} {
			m.Profile[key] = d.config.Services["pyroscope"][key]
		}
	}
	if err := m.save(dest); err != nil {
		return err
	}
	if err := snapshot(root, dest, compose, d, &m); err != nil {
		return err
	}
	fmt.Println("Backup ready:", dest)
	fmt.Println("This local backup contains secrets and is not protection against losing the host.")
	return nil
}

func snapshot(root, dest string, compose []string, d deployment, m *manifest) (err error) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	defer func() {
		fmt.Println("Restarting the previously running observability services.")
		err = errors.Join(err, runCompose(context.Background(), compose, append([]string{"start"}, d.services...)...))
	}()
	fmt.Println("Stopping observability services for a consistent cold snapshot:", strings.Join(d.services, ", "))
	if err = runCompose(ctx, compose, append([]string{"stop", "-t", "60"}, d.services...)...); err != nil {
		return err
	}
	for _, name := range d.volumes {
		record, err := archiveVolume(ctx, dest, name)
		if err != nil {
			return err
		}
		m.Volumes = append(m.Volumes, record)
		fmt.Println("Archived", name, record.Bytes, "bytes")
	}
	m.Configuration, err = configuration(ctx, root, dest, m.Files)
	if err != nil {
		return err
	}
	m.Complete = true
	return m.save(dest)
}

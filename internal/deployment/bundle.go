package deployment

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"victoria/internal/checkout"
	"victoria/internal/configfile"
)

type bundle struct {
	Settings
	root, stage, relative string
	tenant                object
	services              object
	collector             object
}

func Project(args []string) error {
	s, check, err := parseSettings(args)
	if err != nil {
		return err
	}
	if check {
		version := s.PHPVersion
		if version == "" {
			version = "not required"
		}
		fmt.Println("Project settings valid:", s.Slug, s.Runtime, "PHP", version)
		return nil
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	target := s.Output
	if target == "" {
		target = filepath.Join(root, "projects", s.Slug)
	}
	target, err = filepath.Abs(target)
	if err != nil {
		return err
	}
	// Resolve the nearest existing ancestor before creating any directories.
	ancestor := filepath.Dir(target)
	for {
		_, err = os.Lstat(ancestor)
		if !os.IsNotExist(err) {
			break
		}
		ancestor = filepath.Dir(ancestor)
	}
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return err
	}
	rest, err := filepath.Rel(ancestor, target)
	if err != nil {
		return err
	}
	target = filepath.Join(resolved, rest)
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return errors.New("keep generated bundles inside the checkout")
	}
	tenant, err := configfile.Read(filepath.Join(root, "secrets/tenants", s.Slug+".json"))
	if err != nil {
		return err
	}
	for _, k := range []string{"ingest_token", "read_token"} {
		if value, ok := tenant[k].(string); !ok || value == "" {
			return fmt.Errorf("missing tenant %s", k)
		}
	}
	if tenant["account"] == nil {
		return errors.New("missing tenant account")
	}
	parent := filepath.Dir(target)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	dir, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if _, err = os.Lstat(target); err == nil {
		return errors.New("bundle already exists")
	} else if !os.IsNotExist(err) {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".bundle-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	templates, err := configfile.Read(filepath.Join(root, "config/service-templates.yaml"))
	if err != nil {
		return err
	}
	services, ok := templates["services"].(object)
	if !ok {
		return errors.New("invalid service templates")
	}
	collector, err := configfile.Read(filepath.Join(root, "config/collector.yaml"))
	if err != nil {
		return err
	}
	if s.Runtime == "native" || s.Runtime == "hypernode" {
		s.Architecture, err = s.targetArchitecture()
		if err != nil {
			return err
		}
	}
	b := bundle{s, root, stage, "./" + relative, tenant, services, collector}
	if err = b.write(); err != nil {
		return err
	}
	if err = os.Rename(stage, target); err != nil {
		return err
	}
	fmt.Println("Private project bundle:", target)
	return nil
}

func (b bundle) file(name, text string, mode os.FileMode) error {
	return configfile.Write(filepath.Join(b.stage, name), []byte(text), mode)
}
func (b bundle) json(name string, data any) error {
	return configfile.JSON(filepath.Join(b.stage, name), data, 0600)
}
func (b bundle) copy(source, target string, mode os.FileMode) error {
	in, err := os.Open(filepath.Join(b.root, source))
	if err != nil {
		return err
	}
	defer in.Close()
	path := filepath.Join(b.stage, target)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
func (b bundle) value(k string) string { return b.tenant[k].(string) }
func (b bundle) service(k string) (object, error) {
	v, ok := b.services[k].(object)
	if !ok {
		return nil, fmt.Errorf("missing %s service template", k)
	}
	return v, nil
}

// Set an existing template field using map keys and array indexes.
func set(root object, value any, path ...any) error {
	var current any = root
	for i, key := range path {
		switch k := key.(type) {
		case string:
			m, ok := current.(object)
			if !ok {
				return fmt.Errorf("invalid template at %v", path[:i])
			}
			if i == len(path)-1 {
				m[k] = value
				return nil
			}
			current = m[k]
		case int:
			a, ok := current.([]any)
			if !ok || k >= len(a) {
				return fmt.Errorf("missing template entry %v", path[:i+1])
			}
			if i == len(path)-1 {
				a[k] = value
				return nil
			}
			current = a[k]
		}
	}
	return errors.New("empty template path")
}

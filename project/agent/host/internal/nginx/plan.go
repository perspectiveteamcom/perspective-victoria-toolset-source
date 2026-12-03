package nginx

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
)

type change struct {
	Path         string  `json:"path"`
	Before       *string `json:"before_sha256"`
	After        string  `json:"after_sha256"`
	Content      string  `json:"content"`
	Replacements int     `json:"replacements,omitempty"`
}
type plan struct {
	Format         int                 `json:"format"`
	Hostname       string              `json:"hostname,omitempty"`
	SourceListener string              `json:"source_listener,omitempty"`
	Listener       string              `json:"listener,omitempty"`
	Routes         int64               `json:"routes,omitempty"`
	Files          []change            `json:"files"`
	Includes       map[string][]string `json:"includes"`
	Aliases        map[string]string   `json:"aliases"`
	Sources        map[string]*string  `json:"sources"`
	Runtime        *generation         `json:"runtime,omitempty"`
}

func hash(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

type edit struct {
	text  string
	count int
}

func (t *tree) plan(changed map[string]edit, host string) *plan {
	p := &plan{Format: 1, Hostname: host, Files: []change{}, Includes: t.includes, Aliases: t.aliases, Sources: map[string]*string{}}
	for name, text := range t.files {
		h := hash(text)
		p.Sources[name] = &h
	}
	for path, e := range changed {
		if t.files[path] != e.text {
			p.Files = append(p.Files, change{path, p.Sources[path], hash(e.text), e.text, e.count})
		}
	}
	sort.Slice(p.Files, func(i, j int) bool { return p.Files[i].Path < p.Files[j].Path })
	return p
}
func (p *plan) check() error {
	if p.Format != 1 || p.Sources == nil {
		return errors.New("invalid Nginx plan")
	}
	for name, expected := range p.Aliases {
		actual, err := hostconfig.Resolve(name)
		if err != nil || actual != expected {
			return errors.New("Nginx configuration symlink changed after preview: " + name)
		}
	}
	for name, expected := range p.Sources {
		if _, err := os.Lstat(name); os.IsNotExist(err) && expected == nil {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil || expected == nil || hash(string(b)) != *expected {
			return errors.New("Nginx configuration changed after preview: " + name)
		}
	}
	for pattern, expected := range p.Includes {
		actual, err := glob(pattern)
		if err != nil || !slices.Equal(actual, expected) {
			return errors.New("Nginx include changed after preview: " + pattern)
		}
	}
	return nil
}
func (p *plan) save(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if err := hostconfig.JSON(filepath.Join(dir, "nginx-plan.json"), p); err != nil {
		return err
	}
	for i, ch := range p.Files {
		if !filepath.IsAbs(ch.Path) || strings.ContainsAny(ch.Path, "\r\n\x00") {
			return errors.New("invalid Nginx configuration path")
		}
		if err := hostconfig.Write(filepath.Join(dir, "nginx-"+strconv.Itoa(i)+".conf"), []byte(ch.Content), 0600); err != nil {
			return err
		}
	}
	return nil
}

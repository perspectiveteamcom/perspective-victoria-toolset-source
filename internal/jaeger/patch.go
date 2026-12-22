package jaeger

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func readJSON(path string, out any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

func replaceIn(file, old, new string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if old == "" || strings.Count(string(data), old) != 1 {
		return fmt.Errorf("unexpected integration point in %s", filepath.Base(file))
	}
	return os.WriteFile(file, []byte(strings.Replace(string(data), old, new, 1)), 0644)
}

func patchUI(base, ui string) error {
	index := filepath.Join(ui, "index.html")
	const config = `{"archiveEnabled": false, "dependencies": {"menuEnabled": false}, "monitor": {"menuEnabled": false}, "tracking": {"trackErrors": false}, "search": {"maxLookback": {"label": "30 days", "value": "30d"}}}`
	if err := replaceIn(index, "const JAEGER_CONFIG = DEFAULT_CONFIG;", "const JAEGER_CONFIG = "+config+";"); err != nil {
		return err
	}
	var critical struct{ File, Before, After string }
	if err := readJSON(filepath.Join(base, "large-traces.json"), &critical); err != nil {
		return err
	}
	if !filepath.IsLocal(critical.File) {
		return errors.New("invalid critical path asset filename")
	}
	if err := replaceIn(filepath.Join(ui, critical.File), critical.Before, critical.After); err != nil {
		return err
	}
	if err := patchFlamegraph(base, ui); err != nil {
		return err
	}
	return bootstrap(base, ui, index)
}

type flamegraphPatch struct {
	File, Start, End string
	Upstream         string `json:"upstream_sha256"`
	Source           string `json:"source_sha256"`
	Compiled         string `json:"compiled_sha256"`
}

// CheckFlamegraphArtifacts verifies the files required by the runtime patcher.
func CheckFlamegraphArtifacts(base string) error {
	_, _, err := loadFlamegraphPatch(base)
	return err
}

func loadFlamegraphPatch(base string) (flamegraphPatch, []byte, error) {
	var p flamegraphPatch
	if err := readJSON(filepath.Join(base, "flamegraph.json"), &p); err != nil {
		return p, nil, err
	}
	source, err := os.ReadFile(filepath.Join(base, "flamegraph.tsx"))
	if err != nil {
		return p, nil, err
	}
	if digest(source) != p.Source {
		return p, nil, errors.New("Jaeger flamegraph artifact/checksum mismatch: flamegraph.tsx")
	}
	compiled, err := os.ReadFile(filepath.Join(base, "flamegraph.js"))
	if err != nil {
		return p, nil, err
	}
	if digest(compiled) != p.Compiled {
		return p, nil, errors.New("Jaeger flamegraph artifact/checksum mismatch: flamegraph.js")
	}
	return p, compiled, nil
}

func patchFlamegraph(base, ui string) error {
	p, compiled, err := loadFlamegraphPatch(base)
	if err != nil {
		return err
	}
	if !filepath.IsLocal(p.File) {
		return errors.New("invalid flamegraph asset filename")
	}
	file := filepath.Join(ui, p.File)
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	value := string(data)
	if strings.Count(value, p.Start) != 1 || strings.Count(value, p.End) != 1 {
		return errors.New("Jaeger flamegraph integration point changed")
	}
	start := strings.Index(value, p.Start) + len(p.Start)
	end := strings.Index(value, p.End)
	if end < start || digest(data[start:end]) != p.Upstream {
		return errors.New("Jaeger flamegraph upstream component changed")
	}
	return os.WriteFile(file, []byte(value[:start]+string(compiled)+value[end:]), 0644)
}

var moduleTag = regexp.MustCompile(`<script type="module" crossorigin src="([^"\n]+)"></script>`)
var modulePath = regexp.MustCompile(`^\./static/[A-Za-z0-9_-]+\.js$`)
var scriptTag = regexp.MustCompile(`<script([ >])`)

func bootstrap(base, ui, index string) error {
	html, err := os.ReadFile(index)
	if err != nil {
		return err
	}
	matches := moduleTag.FindAllStringSubmatch(string(html), -1)
	if len(matches) != 1 || !modulePath.MatchString(matches[0][1]) {
		return errors.New("Jaeger UI module entry point changed")
	}
	modules, err := filepath.Glob(filepath.Join(ui, "static", "*.js"))
	if err != nil {
		return err
	}
	hash := sha256.New()
	for _, file := range modules {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%s%c", filepath.Base(file), 0)
		hash.Write(data)
	}
	suffix := "-obs-" + hex.EncodeToString(hash.Sum(nil))[:16] + ".js"
	pairs := make([]string, 0, len(modules)*2)
	for _, file := range modules {
		name := filepath.Base(file)
		pairs = append(pairs, name, strings.TrimSuffix(name, ".js")+suffix)
	}
	rewrite := strings.NewReplacer(pairs...)
	for _, file := range modules {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if err = os.WriteFile(file, []byte(rewrite.Replace(string(data))), 0644); err != nil {
			return err
		}
		if err = os.Rename(file, strings.TrimSuffix(file, ".js")+suffix); err != nil {
			return err
		}
	}
	entry := rewrite.Replace(matches[0][1])
	adapter, err := os.ReadFile(filepath.Join(base, "compat.js"))
	if err != nil {
		return err
	}
	script := append(adapter, fmt.Sprintf("\nawait import(%q);\n", entry)...)
	name := "bootstrap-" + digest(script)[:16] + ".js"
	if err = os.WriteFile(filepath.Join(ui, name), script, 0644); err != nil {
		return err
	}
	text := strings.ReplaceAll(rewrite.Replace(string(html)), `src="`+entry+`"`, `src="./`+name+`"`)
	return os.WriteFile(index, []byte(scriptTag.ReplaceAllString(text, `<script data-cfasync="false"${1}`)), 0644)
}

package release

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

type Plan struct {
	Link      string            `json:"link"`
	Parent    string            `json:"link_parent"`
	Target    string            `json:"target"`
	Previous  string            `json:"previous"`
	Candidate string            `json:"candidate"`
	Before    map[string]string `json:"before"`
	After     map[string]string `json:"after"`
}

func Paths(c hostconfig.Settings) (*Plan, error) {
	candidate := c["release_candidate"]
	if candidate == "" {
		return nil, nil
	}
	if c["fpm_mode"] != "isolated" {
		return nil, errors.New("paired release switch requires a separate isolated FPM master")
	}
	link := c["magento_root"]
	for _, p := range []string{link, candidate} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return nil, errors.New("use absolute release paths without dot segments")
		}
	}
	target, err := os.Readlink(link)
	if err != nil {
		return nil, errors.New("Magento root must be an existing release symlink")
	}
	previous, err := filepath.EvalSymlinks(link)
	if err != nil {
		return nil, err
	}
	actual, err := filepath.EvalSymlinks(candidate)
	if err != nil || actual != candidate {
		return nil, errors.New("use physical candidate release path")
	}
	if previous == candidate || strings.HasPrefix(previous, candidate+"/") || strings.HasPrefix(candidate, previous+"/") {
		return nil, errors.New("select a separate Magento release directory")
	}
	info, err := os.Stat(filepath.Join(candidate, "bin/magento"))
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("candidate release lacks bin/magento")
	}
	if c["supervisor_config"] != "" {
		return nil, errors.New("paired release deployment with Supervisor requires deployment pipeline integration")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(link))
	if err != nil {
		return nil, err
	}
	return &Plan{Link: link, Parent: parent, Target: target, Previous: previous, Candidate: candidate}, nil
}
func fingerprint(root string) (map[string]string, error) {
	result := map[string]string{}
	for _, name := range strings.Fields("composer.json composer.lock vendor/composer/installed.json app/etc/config.php app/etc/env.php pub/index.php bin/magento") {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return nil, err
		}
		result[name] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	return result, nil
}
func schema(root string) (map[string][2]string, error) {
	var lock struct {
		Packages []struct {
			Name, Version, Type string
			Source              struct{ Reference string }
		}
	}
	if err := hostconfig.Read(filepath.Join(root, "composer.lock"), &lock); err != nil {
		return nil, err
	}
	set := map[string][2]string{}
	for _, p := range lock.Packages {
		if !strings.HasPrefix(p.Name, "perspective/module-observability") && (strings.HasPrefix(p.Name, "magento/") || p.Type == "magento2-module") {
			set[p.Name] = [2]string{p.Version, p.Source.Reference}
		}
	}
	return set, nil
}
func Preview(c hostconfig.Settings) (*Plan, error) {
	p, err := Paths(c)
	if err != nil || p == nil {
		return p, err
	}
	p.Before, err = fingerprint(p.Previous)
	if err != nil {
		return nil, err
	}
	p.After, err = fingerprint(p.Candidate)
	if err != nil {
		return nil, err
	}
	if p.Before["app/etc/env.php"] != p.After["app/etc/env.php"] {
		return nil, errors.New("candidate must use same Magento environment")
	}
	before, err := schema(p.Previous)
	if err != nil {
		return nil, err
	}
	after, err := schema(p.Candidate)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(before, after) {
		return nil, errors.New("do not combine Magento/module upgrades with tracing provider switch")
	}
	return p, nil
}
func (p *Plan) Check(switched bool) error {
	target := p.Previous
	if switched {
		target = p.Candidate
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(p.Link))
	if err != nil || parent != p.Parent {
		return errors.New("Magento release link parent changed")
	}
	if _, err = os.Readlink(p.Link); err != nil {
		return errors.New("Magento release link changed outside this transaction")
	}
	current, err := filepath.EvalSymlinks(p.Link)
	if err != nil || current != target {
		return errors.New("Magento release link changed outside this transaction")
	}
	for _, item := range []struct {
		root  string
		files map[string]string
	}{{p.Previous, p.Before}, {p.Candidate, p.After}} {
		a, err := fingerprint(item.root)
		if err != nil || !reflect.DeepEqual(a, item.files) {
			return errors.New("Magento release metadata/bootstrap changed after preview")
		}
	}
	return nil
}
func (p *Plan) Switch(restore bool) error {
	if restore {
		current, err := filepath.EvalSymlinks(p.Link)
		if err == nil && current == p.Previous {
			return p.Check(false)
		}
	}
	if err := p.Check(restore); err != nil {
		return err
	}
	st, err := os.Lstat(p.Link)
	if err != nil {
		return err
	}
	b := make([]byte, 12)
	if _, err = rand.Read(b); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(p.Link), fmt.Sprintf(".observability-release-%x", b))
	target := p.Candidate
	if restore {
		target = p.Target
	}
	if err = os.Symlink(target, tmp); err != nil {
		return err
	}
	defer os.Remove(tmp)
	meta := st.Sys().(*syscall.Stat_t)
	if err = os.Lchown(tmp, int(meta.Uid), int(meta.Gid)); err != nil {
		return err
	}
	current, err := os.Lstat(p.Link)
	if err != nil || !os.SameFile(st, current) {
		return errors.New("Magento release link changed during deployment")
	}
	if err = os.Rename(tmp, p.Link); err != nil {
		return err
	}
	dir, err := os.Open(p.Parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
func (p *Plan) Idle() error {
	php := regexp.MustCompile(`^php(?:[0-9]+(?:\.[0-9]+)*)?$`)
	deadline := time.Now().Add(30 * time.Second)
	for {
		processes, err := filepath.Glob("/proc/[0-9]*")
		if err != nil {
			return err
		}
		var busy []string
		for _, proc := range processes {
			binary, err := os.Readlink(filepath.Join(proc, "exe"))
			if err != nil || !php.MatchString(filepath.Base(binary)) {
				continue
			}
			cwd, err := os.Readlink(filepath.Join(proc, "cwd"))
			if err != nil {
				continue
			}
			args, err := os.ReadFile(filepath.Join(proc, "cmdline"))
			if err != nil {
				continue
			}
			local := cwd == p.Previous || cwd == p.Candidate || strings.HasPrefix(cwd, p.Previous+"/") || strings.HasPrefix(cwd, p.Candidate+"/")
			for _, s := range strings.Split(string(args), "\x00") {
				for _, prefix := range []string{p.Link, p.Previous, p.Candidate} {
					if strings.HasPrefix(s, prefix+"/") {
						local = true
					}
				}
			}
			if local {
				busy = append(busy, filepath.Base(proc))
			}
		}
		if len(busy) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("project CLI jobs still running (PIDs: %s)", strings.Join(busy, ", "))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

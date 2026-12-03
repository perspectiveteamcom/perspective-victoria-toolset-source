package hypernode

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// supervisorDirDefault is Hypernode's app-user Supervisor include location.
	supervisorDirDefault = "/data/web/supervisor"
	currentLink          = "releases/current"
	stepsKept            = 3
	healthTimeout        = 60 * time.Second
)

type lifecycle struct {
	Settings
	bundle string
	out    io.Writer
}

func newLifecycle(bundle string, out io.Writer) (*lifecycle, error) {
	s, err := LoadSettings(bundle)
	if err != nil {
		return nil, err
	}
	return &lifecycle{Settings: s, bundle: bundle, out: out}, nil
}

func Install(args []string, out io.Writer) error {
	f := flag.NewFlagSet("hypernode install", flag.ContinueOnError)
	bundle := f.String("bundle", "", "bundle directory (agent/ contents)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *bundle == "" || f.NArg() != 0 {
		return errors.New("usage: observability-agent hypernode install --bundle DIR")
	}
	l, err := newLifecycle(*bundle, out)
	if err != nil {
		return err
	}
	return l.install()
}

func Upgrade(args []string, out io.Writer) error {
	f := flag.NewFlagSet("hypernode upgrade", flag.ContinueOnError)
	bundle := f.String("bundle", "", "new bundle directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *bundle == "" || f.NArg() != 0 {
		return errors.New("usage: observability-agent hypernode upgrade --bundle DIR")
	}
	l, err := newLifecycle(*bundle, out)
	if err != nil {
		return err
	}
	return l.upgrade()
}

func Rollback(args []string, out io.Writer) error {
	f := flag.NewFlagSet("hypernode rollback", flag.ContinueOnError)
	root := f.String("root", "", "installed agent root")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *root == "" || f.NArg() != 0 {
		return errors.New("usage: observability-agent hypernode rollback --root DIR")
	}
	l := &lifecycle{Settings: Settings{AgentRoot: *root, Project: projectName(*root)}, bundle: "", out: out}
	return l.rollback()
}

func projectName(root string) string {
	base := filepath.Base(root)
	return strings.TrimPrefix(base, "observability-")
}

// install stages a new release, activates it and verifies Supervisor state.
// The first activation keeps no previous release; later ones do and can roll
// back. Queues and offsets under state/ are never touched by install paths.
func (l *lifecycle) install() error {
	if os.Geteuid() == 0 {
		return errors.New("run as the app user, not root")
	}
	staged, err := l.stage()
	if err != nil {
		return err
	}
	previous, hadCurrent := l.currentRelease()
	if err = l.activate(staged); err != nil {
		if hadCurrent {
			fmt.Fprintln(l.out, "Activation failed; rolling back to the previous release.")
			if rbErr := l.restore(previous); rbErr != nil {
				return errors.Join(err, fmt.Errorf("rollback incomplete: %w", rbErr))
			}
		}
		return err
	}
	if err = l.prune(); err != nil {
		return err
	}
	return l.verify()
}

// upgrade applies a new bundle over an active installation atomically.
func (l *lifecycle) upgrade() error {
	if os.Geteuid() == 0 {
		return errors.New("run as the app user, not root")
	}
	if _, err := os.Lstat(filepath.Join(l.AgentRoot, currentLink)); err != nil {
		return errors.New("no active installation; run install first")
	}
	return l.install()
}

func (l *lifecycle) stage() (release string, err error) {
	// Copy the bundle into a fresh release directory.
	releases := filepath.Join(l.AgentRoot, "releases")
	if err = os.MkdirAll(releases, 0700); err != nil {
		return "", err
	}
	staged, err := os.MkdirTemp(releases, time.Now().UTC().Format("20060102T150405")+"-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(staged)
		}
	}()
	if err = copyTree(l.bundle, staged); err != nil {
		return "", err
	}
	if _, err = verifySHA256SUMS(filepath.Join(staged, "bin")); err != nil {
		return "", fmt.Errorf("staged binaries: %w", err)
	}
	for _, name := range []string{"collector.yaml", "scrape.yml", "supervisor.conf", "agent.env", "write-token"} {
		if err = os.Chmod(filepath.Join(staged, name), 0600); err != nil {
			return "", err
		}
	}
	return staged, nil
}

func (l *lifecycle) activate(staged string) error {
	// Point current at the staged release; the durable state (queues,
	// offsets, supervisor logs) lives outside releases/ and survives.
	link := filepath.Join(l.AgentRoot, currentLink)
	if err := os.Symlink(filepath.Base(staged), link+".next"); err != nil {
		return err
	}
	if err := os.Rename(link+".next", link); err != nil {
		os.Remove(link + ".next")
		os.RemoveAll(staged)
		return err
	}
	// Durable directories referenced by configs.
	for _, d := range []string{"state", filepath.Join("state", "collector"), filepath.Join("state", "metrics"), filepath.Join("state", "supervisor")} {
		if err := os.MkdirAll(filepath.Join(l.AgentRoot, d), 0700); err != nil {
			return err
		}
	}
	// Supervisor program definitions live in Hypernode's app include dir.
	// Only this project's file is managed.
	dir := os.Getenv("OBSERVABILITY_SUPERVISOR_DIR")
	if dir == "" {
		dir = supervisorDirDefault
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	target := filepath.Join(dir, "observability-"+l.Project+".conf")
	body, err := os.ReadFile(filepath.Join(staged, "supervisor.conf"))
	if err != nil {
		return err
	}
	if err = atomicWrite(target, body, 0600); err != nil {
		return err
	}
	return l.recordRelease(staged)
}

// recordRelease appends the activation to the durable journal under state/.
func (l *lifecycle) recordRelease(staged string) error {
	history, err := l.history()
	if err != nil {
		return err
	}
	history = append(history, filepath.Base(staged))
	if len(history) > stepsKept+2 {
		history = history[len(history)-stepsKept-2:]
	}
	data, err := json.Marshal(history)
	if err != nil {
		return err
	}
	dir := filepath.Join(l.AgentRoot, "state")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, "releases.json"), data, 0600)
}

// history returns activated release names in activation order.
func (l *lifecycle) history() ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(l.AgentRoot, "state", "releases.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	if err = json.Unmarshal(raw, &names); err != nil {
		return nil, fmt.Errorf("invalid release journal: %w", err)
	}
	return names, nil
}

// currentRelease reports the active release name, if any.
func (l *lifecycle) currentRelease() (string, bool) {
	link := filepath.Join(l.AgentRoot, currentLink)
	target, err := os.Readlink(link)
	if err != nil {
		return "", false
	}
	return target, true
}

// restore points current back at the given release and reloads Supervisor.
func (l *lifecycle) restore(release string) error {
	if release == "" {
		return errors.New("no previous release to restore")
	}
	link := filepath.Join(l.AgentRoot, currentLink)
	if err := os.Symlink(release, link+".next"); err != nil {
		return err
	}
	if err := os.Rename(link+".next", link); err != nil {
		os.Remove(link + ".next")
		return err
	}
	return supervisorReload()
}

func (l *lifecycle) rollback() error {
	current, ok := l.currentRelease()
	if !ok {
		return errors.New("no active release")
	}
	history, err := l.history()
	if err != nil {
		return err
	}
	var previous string
	for i := len(history) - 1; i >= 0; i-- {
		if history[i] == current {
			if i > 0 {
				previous = history[i-1]
			}
			break
		}
	}
	if previous == "" {
		return errors.New("no previous release to roll back to")
	}
	if _, err = os.Stat(filepath.Join(l.AgentRoot, "releases", previous)); err != nil {
		return fmt.Errorf("previous release %s is missing on disk: %w", previous, err)
	}
	fmt.Fprintf(l.out, "Rolling back %s from %s to %s.\n", l.AgentRoot, current, previous)
	if err = l.restore(previous); err != nil {
		return err
	}
	return l.verify()
}

// verify confirms owned programs are running and answer locally.
func (l *lifecycle) verify() error {
	if err := supervisorReload(); err != nil {
		return err
	}
	deadline := time.Now().Add(healthWindow())
	for _, name := range ownedComponents(l) {
		state, err := supervisor("status", Program(l.Project, name))
		for time.Now().Before(deadline) {
			if err == nil && strings.Contains(state, "RUNNING") {
				break
			}
			time.Sleep(2 * time.Second)
			state, err = supervisor("status", Program(l.Project, name))
		}
		if err != nil || !strings.Contains(state, "RUNNING") {
			return fmt.Errorf("%s did not reach RUNNING: %s (%v)", name, state, err)
		}
	}
	return nil
}

// healthWindow returns how long verify waits for RUNNING; tests shorten it
// through the environment instead of sleeping for the production minute.
func healthWindow() time.Duration {
	if v := os.Getenv("OBSERVABILITY_HEALTH_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return healthTimeout
}

func ownedComponents(l *lifecycle) []string {
	features := l.Features
	if l.bundle != "" {
		// Features come from the staged bundle settings.
		if s, err := LoadSettings(l.bundle); err == nil {
			features = s.Features
		}
	}
	on := Components(features)
	names := make([]string, 0, len(on))
	for name, enabled := range on {
		if enabled {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// supervisorReload applies only this project's Supervisor definitions via
// reread+update. Hypernode's supervisord picks up new .conf includes on reread.
func supervisorReload() error {
	if _, err := supervisor("reread"); err != nil {
		return fmt.Errorf("supervisorctl reread: %w", err)
	}
	if _, err := supervisor("update"); err != nil {
		return fmt.Errorf("supervisorctl update: %w", err)
	}
	return nil
}

// sortedReleases lists release directory names, oldest first, following the
// naming scheme from stage(); entries not matching the scheme are skipped.
func sortedReleases(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() || !releasePattern(e.Name()) {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}

func releasePattern(name string) bool {
	// 20060102T150405-<random>: reject path escapes and odd shapes.
	if len(name) < len("20060102T150405-") {
		return false
	}
	if _, err := time.Parse("20060102T150405", name[:15]); err != nil {
		return false
	}
	return filepath.IsLocal(name)
}

// prune removes releases outside the newest activation window from the
// journal, keeping the active release and enough predecessors to roll back.
func (l *lifecycle) prune() error {
	history, err := l.history()
	if err != nil {
		return err
	}
	current, _ := l.currentRelease()
	keep := map[string]bool{current: true}
	for _, r := range history[max(0, len(history)-stepsKept):] {
		keep[r] = true
	}
	releases, err := sortedReleases(filepath.Join(l.AgentRoot, "releases"))
	if err != nil {
		return err
	}
	for _, r := range releases {
		if keep[r] {
			continue
		}
		if err = os.RemoveAll(filepath.Join(l.AgentRoot, "releases", r)); err != nil {
			return err
		}
	}
	return nil
}

func copyTree(source, dest string) error {
	return filepath.WalkDir(source, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			return os.Mkdir(target, 0700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		return errors.Join(err, out.Close())
	})
}

// atomicWrite installs content via a temporary file in the same directory.
func atomicWrite(path string, body []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".new-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err = tmp.Write(body); err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// localHealth probes a loopback HTTP endpoint for status reporting.
func localHealth(port int, path string) (int, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + path)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

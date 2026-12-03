package rabbitmq

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
)

type pinnedCLI struct {
	Resolved string     `json:"resolved"`
	State    *fileState `json:"state"`
}
type service struct {
	Unit string               `json:"unit_sha256"`
	CLI  map[string]pinnedCLI `json:"cli"`
}
type intent struct {
	Before   *fileState   `json:"before"`
	Parent   string       `json:"parent"`
	Versions []*fileState `json:"versions"`
}
type event struct {
	At     string `json:"at"`
	Status string `json:"status"`
	Phase  string `json:"phase"`
}
type record struct {
	Schema  int               `json:"schema"`
	Version int               `json:"recovery_version"`
	Kind    string            `json:"kind"`
	Project string            `json:"project"`
	Status  string            `json:"status"`
	Phase   string            `json:"phase"`
	Backup  string            `json:"backup"`
	Started string            `json:"started_at"`
	Updated string            `json:"updated_at"`
	Ready   bool              `json:"snapshot_ready"`
	Hashes  map[string]string `json:"snapshot_sha256"`
	History []event           `json:"history"`
}

func serviceState(c settings) (service, error) {
	unit, err := unitDigest(c)
	if err != nil {
		return service{}, err
	}
	s := service{unit, map[string]pinnedCLI{}}
	for _, name := range []string{"rabbitmqctl", "rabbitmq-diagnostics", "rabbitmq-plugins"} {
		path := filepath.Join(filepath.Dir(c["rabbitmq_ctl"]), name)
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return s, err
		}
		state, err := journal.StateOf(resolved)
		if err != nil || state == nil {
			return s, errors.New("missing RabbitMQ CLI: " + path)
		}
		s.CLI[path] = pinnedCLI{resolved, state}
	}
	return s, nil
}
func installerSnapshots(script string) (map[string]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	files := map[string]string{"observability-agent.snapshot": exe}
	if script != "" {
		files["setup.sh.snapshot"] = script
		files["setup-support.py.snapshot"] = filepath.Join(filepath.Dir(script), "setup-support.py")
	}
	return files, nil
}
func begin(c settings, backup, script string) error {
	receipt, err := receiptPath(c)
	if err != nil {
		return err
	}
	state := filepath.Dir(receipt)
	if err = journal.Guard(state); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(backup)
	if err != nil || backup != real || filepath.Dir(backup) != filepath.Join(state, "backups") {
		return errors.New("RabbitMQ backup must belong to the project state directory")
	}
	dir := filepath.Join(backup, "rabbitmq")
	p, err := load(filepath.Join(dir, "plan.json"))
	if err != nil {
		return err
	}
	if err = p.check(c, false); err != nil {
		return err
	}
	selected := settings{}
	for _, k := range []string{"project", "metric_rabbitmq", "rabbitmq_mode", "rabbitmq_ctl", "rabbitmq_service", "rabbitmq_config", "rabbitmq_port", "address_rabbitmq", "rabbitmq_metrics_path"} {
		if v, ok := c[k]; ok {
			selected[k] = v
		}
	}
	if err = hostconfig.JSON(filepath.Join(dir, "settings.json"), selected); err != nil {
		return err
	}
	svc, err := serviceState(c)
	if err != nil {
		return err
	}
	if err = hostconfig.JSON(filepath.Join(dir, "service.json"), svc); err != nil {
		return err
	}
	entries := map[string]intent{}
	for _, name := range []string{p.Receipt.Config, p.Receipt.PluginsFile, receipt} {
		before, ok := p.Sources[name]
		if !ok {
			return errors.New("missing original RabbitMQ state")
		}
		if before != nil {
			if err = copyState(name, filepath.Join(dir, "files", name), before); err != nil {
				return err
			}
		}
		after := p.stateAfter(name)
		if name == receipt {
			after, err = journal.StateOf(filepath.Join(dir, "receipt.json"))
			if err != nil {
				return err
			}
		}
		parent, err := hostconfig.Resolve(filepath.Dir(name))
		if err != nil {
			return err
		}
		entries[name] = intent{before, parent, []*fileState{after}}
	}
	if err = journal.Durable(filepath.Join(dir, "file-intents.json"), entries); err != nil {
		return err
	}
	installers, err := installerSnapshots(script)
	if err != nil {
		return err
	}
	for name, path := range installers {
		s, err := journal.StateOf(path)
		if err != nil {
			return err
		}
		if err = copyState(path, filepath.Join(dir, name), s); err != nil {
			return err
		}
	}
	if err = journal.SyncTree(dir); err != nil {
		return err
	}
	hashes := map[string]string{}
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		s, err := journal.StateOf(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(backup, path)
		if err == nil {
			hashes[rel] = s.SHA
		}
		return err
	})
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	r := record{1, 1, "rabbitmq_prepare", c["project"], "applying", "rabbitmq-files", backup, now, now, true, hashes, []event{{now, "applying", "rabbitmq-files"}}}
	return journal.Durable(filepath.Join(backup, "deployment.json"), r)
}

func material(backup, script string) (settings, *plan, error) {
	var r record
	if err := hostconfig.Read(filepath.Join(backup, "deployment.json"), &r); err != nil {
		return nil, nil, err
	}
	if r.Schema != 1 || r.Kind != "rabbitmq_prepare" || r.Version != 1 || !r.Ready || r.Backup != backup {
		return nil, nil, errors.New("invalid RabbitMQ recovery journal")
	}
	for name, hash := range r.Hashes {
		if !filepath.IsLocal(name) || filepath.Clean(name) != name {
			return nil, nil, errors.New("invalid RabbitMQ snapshot path")
		}
		path := filepath.Join(backup, name)
		real, err := filepath.EvalSymlinks(path)
		if err != nil || real != path {
			return nil, nil, errors.New("RabbitMQ recovery snapshot path changed")
		}
		s, err := journal.StateOf(path)
		if err != nil || s == nil || s.SHA != hash {
			return nil, nil, errors.New("RabbitMQ recovery snapshot changed: " + name)
		}
	}
	files, err := installerSnapshots(script)
	if err != nil {
		return nil, nil, err
	}
	if _, legacy := r.Hashes["rabbitmq/setup.sh.snapshot"]; legacy {
		exe, err := os.Executable()
		if err != nil {
			return nil, nil, err
		}
		if script == "" {
			script = filepath.Join(filepath.Dir(exe), "setup.sh")
		}
		files["setup.sh.snapshot"] = script
		files["setup-support.py.snapshot"] = filepath.Join(filepath.Dir(script), "setup-support.py")
	} else {
		delete(files, "setup.sh.snapshot")
		delete(files, "setup-support.py.snapshot")
		if r.Hashes["rabbitmq/observability-agent.snapshot"] == "" {
			return nil, nil, errors.New("missing installer identity")
		}
	}
	for name, path := range files {
		expected, ok := r.Hashes["rabbitmq/"+name]
		if !ok && name == "observability-agent.snapshot" {
			continue
		} // Pre-Go journals pin only the two original files.
		s, err := journal.StateOf(path)
		if err != nil || s == nil || s.SHA != expected {
			return nil, nil, errors.New("use the same installer bundle/version that prepared RabbitMQ")
		}
	}
	dir := filepath.Join(backup, "rabbitmq")
	c, err := hostconfig.Load(filepath.Join(dir, "settings.json"))
	if err != nil {
		return nil, nil, err
	}
	receipt, err := receiptPath(c)
	if err != nil || c["project"] != r.Project || filepath.Dir(backup) != filepath.Join(filepath.Dir(receipt), "backups") {
		return nil, nil, errors.New("RabbitMQ recovery belongs to another project")
	}
	var svc service
	if err = hostconfig.Read(filepath.Join(dir, "service.json"), &svc); err != nil {
		return nil, nil, err
	}
	actual, err := serviceState(c)
	if err != nil || !reflect.DeepEqual(actual, svc) {
		return nil, nil, errors.New("RabbitMQ service definition or CLI changed outside setup")
	}
	if err = journal.Check(dir); err != nil {
		return nil, nil, err
	}
	p, err := load(filepath.Join(dir, "plan.json"))
	if err != nil {
		return nil, nil, err
	}
	var entries map[string]intent
	if err = hostconfig.Read(filepath.Join(dir, "file-intents.json"), &entries); err != nil {
		return nil, nil, err
	}
	for name, expected := range p.Sources {
		if _, managed := entries[name]; managed {
			continue
		}
		s, err := journal.StateOf(name)
		if err != nil || !reflect.DeepEqual(s, expected) {
			return nil, nil, errors.New("independent RabbitMQ configuration edit preserved: " + name)
		}
	}
	if err = p.checkIncludes(); err != nil {
		return nil, nil, err
	}
	pid, err := mainPID(c)
	if err != nil {
		return nil, nil, err
	}
	if pid != "0" {
		s, err := brokerStatus(c)
		if err != nil {
			return nil, nil, err
		}
		if string(s.PID) != pid || !reflect.DeepEqual(s.Config, p.Before.Config) || s.PluginsFile != p.Before.PluginsFile || len(s.Alarms) > 0 || s.Maintenance {
			return nil, nil, errors.New("RabbitMQ runtime identity or health changed")
		}
		if err = standalone(c); err != nil {
			return nil, nil, err
		}
	}
	return c, p, nil
}

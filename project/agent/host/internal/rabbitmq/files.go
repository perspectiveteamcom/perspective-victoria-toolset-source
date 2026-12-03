package rabbitmq

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
)

func copyState(source, dest string, state *fileState) error {
	if state == nil {
		return errors.New("missing original file state")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	return journal.Publish(source, dest, state, true, func(*fileState) error { return nil })
}
func recorded(source, dest string, before, after *fileState, manifest string, check func() error) error {
	if after == nil {
		return errors.New("incomplete RabbitMQ publication state")
	}
	return journal.Publish(source, dest, after, true, func(actual *fileState) error {
		live, err := journal.StateOf(dest)
		if err != nil || !reflect.DeepEqual(live, before) {
			return errors.New("RabbitMQ configuration changed before publication: " + dest)
		}
		if check != nil {
			if err = check(); err != nil {
				return err
			}
		}
		values := map[string]string{}
		if err = hostconfig.Read(manifest, &values); err != nil && !os.IsNotExist(err) {
			return err
		}
		values[dest] = actual.SHA
		return journal.Durable(manifest, values)
	})
}
func load(path string) (*plan, error) {
	var p plan
	if err := hostconfig.Read(path, &p); err != nil {
		return nil, err
	}
	if p.Format != 1 || p.Before == nil || len(p.Before.Identity) != 2 || p.Sources == nil {
		return nil, errors.New("invalid RabbitMQ plan")
	}
	return &p, nil
}
func (p *plan) stateAfter(name string) *fileState {
	for _, f := range p.Files {
		if f.Path == name {
			return f.After
		}
	}
	return p.Sources[name]
}
func (p *plan) checkIncludes() error {
	for pattern, expected := range p.Includes {
		actual, err := confFiles(pattern)
		if err != nil || !slices.Equal(actual, expected) {
			return errors.New("RabbitMQ configuration file set changed after preview")
		}
	}
	return nil
}
func (p *plan) check(c settings, applied bool) error {
	for name, before := range p.Sources {
		expected := before
		if applied {
			expected = p.stateAfter(name)
		}
		actual, err := journal.StateOf(name)
		if err != nil || !reflect.DeepEqual(actual, expected) {
			return errors.New("RabbitMQ configuration changed after preview: " + name)
		}
	}
	if err := p.checkIncludes(); err != nil {
		return err
	}
	if !applied {
		cur, err := inspect(c)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(cur, p.Before) {
			return errors.New("RabbitMQ runtime changed after preview")
		}
		return nil
	}
	s, err := brokerStatus(c)
	if err != nil {
		return err
	}
	if string(s.PID) != p.Before.Identity[0] || !slices.Equal(s.Plugins, p.Before.Plugins) || !slices.Equal(s.Config, p.Before.Config) || !reflect.DeepEqual(s.Listeners, p.Before.Listeners) {
		return errors.New("RabbitMQ runtime changed before restart")
	}
	return nil
}
func installFile(dir, index, manifest string) error {
	p, err := load(filepath.Join(dir, "plan.json"))
	if err != nil {
		return err
	}
	i, err := strconv.Atoi(index)
	if err != nil || i < 0 || i >= len(p.Files) {
		return errors.New("invalid RabbitMQ file index")
	}
	f := p.Files[i]
	return recorded(filepath.Join(dir, "file-"+strconv.Itoa(i)), f.Path, f.Before, f.After, manifest, nil)
}
func restoreCheck(c settings, dir string) error {
	p, err := load(filepath.Join(dir, "plan.json"))
	if err != nil {
		return err
	}
	for _, f := range p.Files {
		s, err := journal.StateOf(f.Path)
		if err != nil || (!reflect.DeepEqual(s, f.Before) && !reflect.DeepEqual(s, f.After)) {
			return errors.New("independent RabbitMQ file or metadata edit preserved: " + f.Path)
		}
	}
	r, err := receiptPath(c)
	if err != nil {
		return err
	}
	original, ok := p.Sources[r]
	if !ok {
		return errors.New("missing receipt state")
	}
	current, err := journal.StateOf(r)
	if err != nil {
		return err
	}
	after, err := journal.StateOf(filepath.Join(dir, "receipt.json"))
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, original) && !reflect.DeepEqual(current, after) {
		return errors.New("RabbitMQ receipt changed independently")
	}
	return nil
}
func installReceipt(dir, manifest string) error {
	c, err := hostconfig.Load(filepath.Join(dir, "settings.json"))
	if err != nil {
		return err
	}
	dest, err := receiptPath(c)
	if err != nil {
		return err
	}
	p, err := load(filepath.Join(dir, "plan.json"))
	if err != nil {
		return err
	}
	src := filepath.Join(dir, "receipt.json")
	s, err := journal.StateOf(src)
	if err != nil {
		return err
	}
	current, err := journal.StateOf(dest)
	if err != nil || (!reflect.DeepEqual(current, p.Sources[dest]) && !reflect.DeepEqual(current, s)) {
		return errors.New("independent RabbitMQ receipt change")
	}
	return recorded(src, dest, current, s, manifest, func() error { return journal.Check(dir) })
}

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

func step(backup, status, phase string) error {
	path := filepath.Join(backup, "deployment.json")
	var r record
	if err := hostconfig.Read(path, &r); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if r.Kind != "rabbitmq_prepare" || (r.Status != "applying" && r.Status != "rolling_back") {
		return errors.New("invalid RabbitMQ journal transition")
	}
	switch status {
	case "applying", "rolling_back", "rolled_back", "committed":
	default:
		return errors.New("unknown RabbitMQ journal state")
	}
	if r.Status == "rolling_back" && status != "rolling_back" && status != "rolled_back" {
		return errors.New("cannot commit a RabbitMQ rollback")
	}
	if status == "rolled_back" || status == "committed" {
		c, p, err := material(backup, "")
		if err != nil {
			return err
		}
		if status == "rolled_back" {
			var entries map[string]intent
			if err = hostconfig.Read(filepath.Join(backup, "rabbitmq", "file-intents.json"), &entries); err != nil {
				return err
			}
			for name, item := range entries {
				s, err := journal.StateOf(name)
				if err != nil || !reflect.DeepEqual(s, item.Before) {
					return errors.New("RabbitMQ original files have not all been restored")
				}
			}
		}
		if err = ready(c, p, status == "rolled_back"); err != nil {
			return err
		}
	}
	r.Updated = time.Now().UTC().Format(time.RFC3339)
	r.Status = status
	r.Phase = phase
	r.History = append(r.History, event{r.Updated, status, phase})
	return journal.Durable(path, r)
}
func recoverPlan(state, script, work string) (string, error) {
	records, err := journal.Pending(state)
	if err != nil {
		return "", err
	}
	if len(records) == 0 {
		return "", nil
	}
	if len(records) != 1 {
		return "", errors.New("more than one pending deployment")
	}
	r := records[0]
	if r["kind"] != "rabbitmq_prepare" {
		return "", nil
	}
	backup := r["backup"].(string)
	c, _, err := material(backup, script)
	if err != nil {
		return "", err
	}
	return backup, hostconfig.JSON(filepath.Join(work, "settings.json"), c)
}
func restore(backup string) error {
	if _, _, err := material(backup, ""); err != nil {
		return err
	}
	if err := step(backup, "rolling_back", "rabbitmq-files-restore"); err != nil {
		return err
	}
	return journal.Restore(filepath.Join(backup, "rabbitmq"))
}
func finish(backup string) error {
	c, _, err := material(backup, "")
	if err != nil {
		return err
	}
	receipt, err := receiptPath(c)
	if err != nil {
		return err
	}
	path := filepath.Join(filepath.Dir(receipt), "settings.json")
	var v map[string]any
	if err = hostconfig.Read(path, &v); err == nil {
		if v["project"] != c["project"] {
			return errors.New("project settings identity changed outside setup")
		}
		v["prepared"] = "no"
		v["finished"] = "no"
		if err = journal.Durable(path, v); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return step(backup, "rolled_back", "rabbitmq-restored")
}

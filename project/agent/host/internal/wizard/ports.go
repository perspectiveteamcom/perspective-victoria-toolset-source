package wizard

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/metricsources"
	"victoria/observability-agent/internal/provision"
)

func (w *Wizard) ports(preflight bool) error {
	mode := "final"
	if preflight {
		mode = "preflight"
	}
	for {
		if err := provision.Validate(w.Config); err != nil {
			return err
		}
		if err := w.save(w.settingsPath()); err != nil {
			return err
		}
		var b bytes.Buffer
		if err := provision.Run([]string{"port-conflicts", w.settingsPath(), mode}, &b); err != nil {
			return err
		}
		if b.Len() == 0 {
			return nil
		}
		fields := strings.Split(strings.TrimSuffix(b.String(), "\x00"), "\x00")
		for i := 0; i < len(fields); i += 4 {
			key, label, port, owner := fields[i], fields[i+1], fields[i+2], fields[i+3]
			w.say(fmt.Sprintf("Порт %s (%s, %s) зайнятий: %s", port, label, key, owner))
			w.say("Перевірити на цьому сервері: sudo ss -ltnp '( sport = :" + port + " )'")
			if !preflight {
				return errors.New("порт став зайнятим після попередньої перевірки")
			}
			if key == "metric_node" {
				w.Config["node_mode"], w.Config["node_address"] = "existing", "127.0.0.1:9100"
				if err := metricsources.ExistingNode(w.Config); err != nil {
					w.Config["node_mode"] = "managed"
					return err
				}
				if !w.yes("Знайдено node exporter. Використати його й продовжити цей прохід?", true) {
					return errors.New("підготовку скасовано")
				}
				continue
			}
			if strings.HasPrefix(key, "metric_") {
				return fmt.Errorf("потрібен вільний порт %s для %s", port, label)
			}
			for {
				value := w.ask("Інший порт для "+label+" ("+key+"); 0 скасовує підготовку", "", false)
				if w.err != nil {
					return w.err
				}
				if value == "0" {
					return errors.New("підготовку скасовано")
				}
				n, err := strconv.Atoi(value)
				if err != nil || n < 1024 || n > 65535 {
					w.say("Введіть номер порту від 1024 до 65535 або 0 для скасування.")
					continue
				}
				previous := w.Config[key]
				w.Config[key] = strconv.Itoa(n)
				if err = provision.Validate(w.Config); err == nil {
					break
				}
				w.Config[key] = previous
				w.say(err.Error())
			}
		}
	}
}

package manager

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"victoria/internal/configfile"
	"victoria/internal/grafana"
)

func (m *manager) activate() error {
	bundle, _, err := m.bundle()
	if err != nil {
		return err
	}
	current, err := m.prepareCompose()
	if err != nil {
		return err
	}
	c := current
	c.files = nil
	for _, file := range current.files {
		path := filepath.Join(filepath.Dir(filepath.Dir(file)), "agent/deployment.json")
		if exists(path) {
			data, err := configfile.Read(path)
			if err != nil {
				return err
			}
			if data["project"] == m.slug {
				continue
			}
		}
		c.files = append(c.files, file)
	}
	c.files = append(c.files, filepath.Join(bundle, "central/compose.yaml"))
	fmt.Println("Буде підключено", m.slug, "із", bundle)
	for _, file := range c.files {
		fmt.Println(" ", file)
	}
	fmt.Println("Grafana буде перезапущено для застосування джерел даних.")
	if !m.yes("Встановити панелі й запустити центральні служби з цією конфігурацією?", false) {
		return nil
	}
	if err = grafana.Upgrade(nil); err != nil {
		return err
	}
	if err = c.syncSharedMonitoring(); err != nil {
		return err
	}
	if err = run(c.cmd("config", "--quiet")); err != nil {
		return err
	}
	if err = m.directories(); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(bundle, "central/datasources.yml"))
	if err != nil {
		return err
	}
	if err = configfile.Write(filepath.Join(m.root, "config/grafana-central/provisioning/datasources", m.slug+".yml"), data, 0644); err != nil {
		return err
	}
	if err = grafana.Install(m.root, filepath.Join(bundle, "central"), m.slug); err != nil {
		return err
	}
	if err = grafana.Upgrade(nil); err != nil {
		return err
	}
	if err = run(c.cmd("config", "--quiet")); err != nil {
		return err
	}
	if err = m.save("compose-files", strings.Join(c.files, "\n")); err != nil {
		return err
	}
	if err = current.stopLegacy(); err != nil {
		return err
	}
	if err = run(c.cmd("up", "-d", "--build")); err != nil {
		return fmt.Errorf("Запуск не завершився. Список Compose-файлів збережено для повтору: %w", err)
	}
	if err = run(c.cmd("restart", "grafana-server")); err != nil {
		return err
	}
	if err = c.reloadAuth(); err != nil {
		return err
	}
	fmt.Println("Панелі та центральні служби підключені.")
	return nil
}

package imagelock

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"gopkg.in/yaml.v3"

	"victoria/internal/checkout"
)

type record struct {
	Reference string   `json:"reference"`
	ID        string   `json:"id"`
	Digests   []string `json:"repo_digests"`
}

func Run(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: observability lock-images")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(root, "config/service-templates.yaml"))
	if err != nil {
		return err
	}
	var config struct {
		Services map[string]struct{ Image string }
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return err
	}
	if len(config.Services) == 0 {
		return errors.New("service template contains no services")
	}
	var names []string
	for name, s := range config.Services {
		if s.Image != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	images := make(map[string]record)
	for _, name := range names {
		ref := config.Services[name].Image
		data, err := exec.Command("docker", "image", "inspect", ref).Output()
		if err != nil {
			return fmt.Errorf("image not present locally: %s: %w", ref, err)
		}
		var info []struct {
			ID          string
			RepoDigests []string
		}
		if err := json.Unmarshal(data, &info); err != nil {
			return err
		}
		if len(info) != 1 || info[0].ID == "" {
			return fmt.Errorf("invalid image inspection for %s", ref)
		}
		if info[0].RepoDigests == nil {
			info[0].RepoDigests = []string{}
		}
		images[name] = record{ref, info[0].ID, info[0].RepoDigests}
	}
	lock := struct {
		Captured float64           `json:"captured_at"`
		Images   map[string]record `json:"images"`
	}{float64(time.Now().UnixNano()) / 1e9, images}
	data, err = json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(root, ".images.lock-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(append(data, '\n')); err == nil {
		err = tmp.Chmod(0644)
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(root, "images.lock.json")); err != nil {
		return err
	}
	fmt.Println("Recorded", len(images), "locally verified images in images.lock.json")
	return nil
}

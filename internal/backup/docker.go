package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

type composeConfig struct {
	Name     string
	Services map[string]map[string]json.RawMessage
}

type container struct {
	Mounts []struct{ Type, Name string }
	Config struct {
		Image  string
		Labels map[string]string
	}
	Image string
}

func dockerOutput(args ...string) ([]byte, error) {
	cmd := exec.Command("docker", args...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

func dockerJSON[T any](args ...string) (T, error) {
	var value T
	data, err := dockerOutput(args...)
	if err == nil {
		err = json.Unmarshal(data, &value)
	}
	return value, err
}

func inspect[T any](kind, id string) (T, error) {
	var zero T
	values, err := dockerJSON[[]T](kind, "inspect", id)
	if err != nil {
		return zero, err
	}
	if len(values) != 1 {
		return zero, fmt.Errorf("expected one Docker %s named %s", kind, id)
	}
	return values[0], nil
}

type deployment struct {
	config            composeConfig
	services, volumes []string
	images            map[string]imageRecord
}

func discover(compose []string) (deployment, error) {
	var d deployment
	config, err := dockerJSON[composeConfig](append(compose, "config", "--format", "json")...)
	if err != nil {
		return d, err
	}
	if config.Name == "" || strings.ContainsAny(config.Name, "/\\") {
		return d, errors.New("invalid Compose project name")
	}
	d.config = config
	running, err := dockerOutput(append(compose, "ps", "--status", "running", "--services")...)
	if err != nil {
		return d, err
	}
	d.services = strings.Fields(string(running))
	if len(d.services) == 0 {
		return d, errors.New("no running services; refusing an ambiguous empty backup")
	}
	ids, err := dockerOutput(append(compose, "ps", "-q")...)
	if err != nil {
		return d, err
	}
	containers, err := dockerJSON[[]container](append([]string{"inspect"}, strings.Fields(string(ids))...)...)
	if err != nil {
		return d, err
	}
	d.images = make(map[string]imageRecord)
	seen := make(map[string]bool)
	for _, c := range containers {
		for _, m := range c.Mounts {
			if m.Type != "volume" || seen[m.Name] {
				continue
			}
			info, err := inspect[struct{ Labels map[string]string }]("volume", m.Name)
			if err != nil {
				return d, err
			}
			if info.Labels["com.docker.compose.project"] != config.Name {
				return d, fmt.Errorf("refusing external/unowned volume: %s", m.Name)
			}
			seen[m.Name] = true
			d.volumes = append(d.volumes, m.Name)
		}
		info, err := inspect[struct{ RepoDigests []string }]("image", c.Image)
		if err != nil {
			return d, err
		}
		d.images[c.Config.Labels["com.docker.compose.service"]] = imageRecord{c.Config.Image, c.Image, info.RepoDigests}
	}
	slices.Sort(d.volumes)
	return d, nil
}

func runCompose(ctx context.Context, compose []string, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", append(compose, args...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

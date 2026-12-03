package checkout

import (
	"errors"
	"os"
	"path/filepath"
)

// Root locates the deployment owning the operator's working directory.
func Root() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	for {
		if info, err := os.Stat(filepath.Join(dir, "config", "service-templates.yaml")); err == nil && info.Mode().IsRegular() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run this command from the observability installation directory")
		}
		dir = parent
	}
}

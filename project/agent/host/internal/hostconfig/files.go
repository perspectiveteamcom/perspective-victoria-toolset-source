package hostconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Settings map[string]string

func (s Settings) Has(feature string) bool {
	for _, f := range strings.Split(s["features"], ",") {
		if f == feature {
			return true
		}
	}
	return false
}

func Read(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("invalid JSON in %s: %w", path, err)
	}
	return nil
}
func Load(path string) (Settings, error) {
	var values map[string]any
	if err := Read(path, &values); err != nil {
		return nil, err
	}
	if values == nil {
		return nil, errors.New("missing settings")
	}
	result := Settings{}
	for k, v := range values {
		switch value := v.(type) {
		case string:
			result[k] = value
		case float64, bool:
			result[k] = fmt.Sprint(value)
		default:
			return nil, errors.New("invalid settings field: " + k)
		}
	}
	return result, nil
}

func Write(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".setup-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func JSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return Write(path, append(b, '\n'), 0600)
}

// Resolve handles future paths and checks symbolic links in the existing prefix.
func Resolve(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if _, err = os.Lstat(path); err == nil {
		return filepath.EvalSymlinks(path)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	parent, err := Resolve(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

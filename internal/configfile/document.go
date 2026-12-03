// Package configfile handles operator-editable Grafana and Compose documents.
package configfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type Object = map[string]any

func Read(path string) (Object, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var value Object
	// Prefer JSON to retain exact numeric values when rewriting panel definitions.
	if json.Valid(data) {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		err = dec.Decode(&value)
	} else {
		err = yaml.Unmarshal(data, &value)
	}
	if err == nil && value == nil {
		err = errors.New("empty configuration: " + path)
	}
	return value, err
}

// ReadYAML also accepts legacy JSON documents and decodes scalar types as YAML.
func ReadYAML(path string) (Object, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var value Object
	err = yaml.Unmarshal(data, &value)
	if err == nil && value == nil {
		err = errors.New("empty configuration: " + path)
	}
	return value, err
}

func Write(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".stage-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func JSON(path string, value any, mode os.FileMode) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return Write(path, append(data, '\n'), mode)
}

// MarshalYAML encodes a configuration document in block-style YAML.
func MarshalYAML(value any) ([]byte, error) {
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// ReplaceStrings transforms values recursively, leaving property names intact.
func ReplaceStrings(value any, rewrite func(string) string) any {
	switch v := value.(type) {
	case string:
		return rewrite(v)
	case []any:
		for i, x := range v {
			v[i] = ReplaceStrings(x, rewrite)
		}
	case Object:
		for key, x := range v {
			v[key] = ReplaceStrings(x, rewrite)
		}
	}
	return value
}

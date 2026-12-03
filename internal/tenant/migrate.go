package tenant

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Preserve custom keys and JSON number precision while editing only url_map.
type object = map[string]any
type editRoutes func(object, []object) ([]object, error)

func objects(value any) ([]object, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, errors.New("expected an array of objects")
	}
	out := make([]object, 0, len(list))
	for _, v := range list {
		o, ok := v.(object)
		if !ok {
			return nil, errors.New("expected a configuration object")
		}
		out = append(out, o)
	}
	return out, nil
}
func stringsOf(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil, errors.New("expected a string array")
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			return nil, errors.New("expected strings")
		}
		out = append(out, s)
	}
	return out, nil
}
func transform(original []byte, edit editRoutes) ([]byte, int, error) {
	var auth object
	decoder := json.NewDecoder(bytes.NewReader(original))
	decoder.UseNumber()
	if err := decoder.Decode(&auth); err != nil {
		return nil, 0, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, 0, errors.New("trailing content in auth file")
	}
	users, err := objects(auth["users"])
	if err != nil {
		return nil, 0, err
	}
	changed := 0
	for _, u := range users {
		var routes []object
		if v, ok := u["url_map"]; ok {
			routes, err = objects(v)
			if err != nil {
				return nil, 0, err
			}
		}
		result, err := edit(u, routes)
		if err != nil {
			return nil, 0, err
		}
		if result != nil {
			u["url_map"] = result
			changed++
		}
	}
	data, err := jsonBytes(auth)
	return data, changed, err
}

func migrate(args []string, kind string, edit editRoutes) error {
	if len(args) != 0 {
		return fmt.Errorf("unexpected arguments for %s", kind)
	}
	return locked(func(root string) error {
		path := filepath.Join(root, "secrets", "auth.yml")
		original, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		data, changed, err := transform(original, edit)
		if err != nil {
			return err
		}
		if changed > 0 {
			if err = saveAuth(path, kind+"-", original, data); err != nil {
				return err
			}
		}
		fmt.Printf("Updated %d credentials for %s.\n", changed, kind)
		return nil
	})
}

func fixedRoute(paths []any, prefix string, drop string, headers any) object {
	return object{"src_paths": paths, "url_prefix": prefix, "drop_src_path_prefix_parts": json.Number(drop), "headers": headers}
}

func lockPreview(path string, apply bool) (*os.File, error) {
	flags, mode := os.O_RDONLY, syscall.LOCK_SH
	if apply {
		flags, mode = os.O_RDWR|os.O_CREATE, syscall.LOCK_EX
	}
	f, err := os.OpenFile(path, flags, 0600)
	if os.IsNotExist(err) && !apply {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), mode); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

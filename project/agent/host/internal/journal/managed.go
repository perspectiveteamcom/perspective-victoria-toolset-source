package journal

import (
	"errors"
	"os"
	"path/filepath"
)

func managed(action, manifest string, args []string) error {
	if (action == "managed-check-all" && len(args) != 0) || (action != "managed-check-all" && len(args) != 1) {
		return errors.New("invalid managed manifest arguments")
	}
	values := map[string]string{}
	if err := read(manifest, &values); err != nil && !os.IsNotExist(err) {
		return err
	}
	if values == nil {
		return errors.New("invalid managed manifest")
	}
	check := func(path, expected string) error {
		actual, err := hash(path)
		if err != nil || actual != expected {
			return errors.New("independent configuration edit preserved: " + path)
		}
		return nil
	}
	switch action {
	case "managed-record":
		path, err := filepath.Abs(args[0])
		if err != nil {
			return err
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		sum, err := hash(path)
		if err != nil {
			return err
		}
		values[path] = sum
		return Durable(manifest, values)
	case "managed-unchanged":
		if sum, ok := values[args[0]]; ok {
			return check(args[0], sum)
		}
	case "managed-check-all":
		for path, sum := range values {
			if err := check(path, sum); err != nil {
				return err
			}
		}
	}
	return nil
}

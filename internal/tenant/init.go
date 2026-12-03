package tenant

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func Init(args []string) error {
	if len(args) > 0 {
		return errors.New("usage: observability init")
	}
	return locked(initialize)
}
func initialize(root string) error {
	env := filepath.Join(root, ".env")
	data, err := os.ReadFile(env)
	if os.IsNotExist(err) {
		var text strings.Builder
		for _, key := range []string{"GRAFANA_PASSWORD", "INGEST_TOKEN", "READ_TOKEN"} {
			value, err := token()
			if err != nil {
				return err
			}
			fmt.Fprintf(&text, "%s=%s\n", key, value)
		}
		if err := create(env, []byte(text.String())); err != nil {
			return err
		}
		data = []byte(text.String())
	} else if err != nil {
		return err
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
		if ok {
			values[key] = value
		}
	}
	for _, key := range []string{"INGEST_TOKEN", "READ_TOKEN"} {
		if values[key] == "" {
			return fmt.Errorf("missing %s in .env", key)
		}
	}
	var suffix strings.Builder
	for _, entry := range []struct {
		key   string
		value int
	}{{"LOCAL_UID", os.Getuid()}, {"LOCAL_GID", os.Getgid()}} {
		if _, ok := values[entry.key]; !ok {
			suffix.WriteString(entry.key + "=" + strconv.Itoa(entry.value) + "\n")
		}
	}
	if err = os.Chmod(env, 0600); err != nil {
		return err
	}
	if suffix.Len() > 0 {
		f, err := os.OpenFile(env, os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		text := suffix.String()
		if len(data) > 0 && data[len(data)-1] != '\n' {
			text = "\n" + text
		}
		_, err = f.WriteString(text)
		if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	users, err := newUsers("", "1", values["INGEST_TOKEN"], values["READ_TOKEN"])
	if err != nil {
		return err
	}
	auth, err := jsonBytes(map[string][]user{"users": users})
	if err != nil {
		return err
	}
	err = create(filepath.Join(root, "secrets", "auth.yml"), auth)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	fmt.Println("Local credentials ready in .env and secrets/auth.yml (mode 0600).")
	return nil
}

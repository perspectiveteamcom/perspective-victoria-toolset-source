package hostconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
)

type Environment struct {
	Keys   []string
	Values map[string]string
}

var envKey = regexp.MustCompile("^[A-Z][A-Z0-9_]*$")

func EnvironmentFile(path string) (*Environment, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	env := &Environment{Values: map[string]string{}}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !envKey.MatchString(k) || strings.ContainsRune(v, 0) {
			return nil, errors.New("invalid environment file")
		}
		env.Set(k, v)
	}
	return env, nil
}
func (e *Environment) Set(k, v string) {
	if _, exists := e.Values[k]; !exists {
		e.Keys = append(e.Keys, k)
	}
	e.Values[k] = v
}
func (e *Environment) String() string {
	var b strings.Builder
	for _, k := range e.Keys {
		b.WriteString(k + "=" + e.Values[k] + "\n")
	}
	return b.String()
}
func Quoted(value string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
	return strings.TrimSuffix(b.String(), "\n")
}

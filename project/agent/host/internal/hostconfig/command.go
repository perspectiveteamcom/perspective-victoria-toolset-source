package hostconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

func Run(args []string, in io.Reader, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("provide a settings operation and path")
	}
	action, path := args[0], args[1]
	switch action {
	case "get":
		if len(args) != 3 {
			return errors.New("provide a field name")
		}
		var d map[string]any
		if err := Read(path, &d); err != nil {
			return err
		}
		value := d[args[2]]
		var s string
		switch v := value.(type) {
		case nil:
			s = ""
		case bool:
			if v {
				s = "True"
			} else {
				s = "False"
			}
		default:
			s = fmt.Sprint(v)
		}
		_, err := fmt.Fprintln(out, s)
		return err
	case "save":
		b, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		data := bytes.Split(b, []byte{0})
		if len(data) > 0 && len(data[len(data)-1]) == 0 {
			data = data[:len(data)-1]
		}
		if len(data)%2 != 0 {
			return errors.New("incomplete settings input")
		}
		c := Settings{}
		for i := 0; i < len(data); i += 2 {
			c[string(data[i])] = string(data[i+1])
		}
		return JSON(path, c)
	case "saved-provider":
		c, err := Load(path)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, Provider(c))
		return err
	case "initial", "fields":
		var c Settings
		var err error
		if action == "initial" {
			c, err = Initial(path)
		} else {
			c, err = Load(path)
		}
		if err != nil {
			return err
		}
		var names []string
		for k := range c {
			names = append(names, k)
		}
		slices.Sort(names)
		for _, k := range names {
			if strings.ContainsRune(k, 0) || strings.ContainsRune(c[k], 0) {
				return errors.New("NUL in settings")
			}
			if _, err = fmt.Fprintf(out, "%s\x00%s\x00", k, c[k]); err != nil {
				return err
			}
		}
		return nil
	}
	return errors.New("unknown settings operation")
}

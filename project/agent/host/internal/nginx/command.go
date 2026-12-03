package nginx

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"victoria/observability-agent/internal/hostconfig"
)

func Run(args []string, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("provide an Nginx operation and its input")
	}
	action, args := args[0], args[1:]
	if strings.HasPrefix(action, "nginx-status-") {
		c, err := hostconfig.Load(args[0])
		if err != nil {
			return err
		}
		switch action {
		case "nginx-status-prepare":
			if len(args) != 2 {
				return errors.New("provide settings and destination")
			}
			return prepareStatus(c, args[1])
		case "nginx-status-check":
			return checkStatus(c)
		case "nginx-status-receipt-path":
			path, err := receiptPath(c)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, path)
			return err
		}
	}
	if action == "nginx-rum-plan" || action == "nginx" || action == "nginx-fastcgi-plan" {
		return create(action, args)
	}
	var p plan
	path := args[0]
	if action == "nginx-plan-files" {
		path = filepath.Join(path, "nginx-plan.json")
	}
	if err := hostconfig.Read(path, &p); err != nil {
		return err
	}
	switch action {
	case "nginx-plan-check":
		return p.check()
	case "nginx-plan-files":
		if err := p.check(); err != nil {
			return err
		}
		for i, ch := range p.Files {
			file := filepath.Join(args[0], "nginx-"+strconv.Itoa(i)+".conf")
			b, err := os.ReadFile(file)
			if err != nil || hash(string(b)) != ch.After {
				return errors.New("prepared Nginx content changed")
			}
			if _, err = fmt.Fprintf(out, "%s\x00%s\x00", file, ch.Path); err != nil {
				return err
			}
		}
	case "nginx-reload-check", "nginx-drain":
		if p.Runtime == nil {
			return errors.New("missing Nginx runtime snapshot")
		}
		return p.Runtime.wait(action == "nginx-drain")
	case "nginx-reload-baseline":
		if len(args) < 2 || len(args) > 3 {
			return errors.New("provide saved plan, destination and optional settings")
		}
		var g *generation
		if len(args) == 3 {
			c, err := hostconfig.Load(args[2])
			if err != nil {
				return err
			}
			dump, _, err := run(c, 15*time.Second, "-T", "-c", c["nginx_main"])
			if err == nil {
				t, err := effective(dump, c["nginx_main"])
				if err != nil {
					return err
				}
				g, err = snapshot(c, t)
				if err != nil {
					return err
				}
			}
		}
		if g == nil {
			if p.Runtime == nil {
				return errors.New("missing saved Nginx runtime")
			}
			v, err := p.Runtime.live()
			if err != nil {
				return err
			}
			g = &v
		}
		return hostconfig.JSON(args[1], map[string]any{"runtime": g})
	default:
		return errors.New("unknown Nginx operation: " + action)
	}
	return nil
}

func create(action string, args []string) error {
	if action == "nginx" {
		if len(args) != 5 {
			return errors.New("provide source, block, include, settings and destination")
		}
		c, err := hostconfig.Load(args[3])
		if err != nil {
			return err
		}
		text, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		s, err := insert(string(text), args[1], args[2], c["project"], c["hostname"], args[1])
		if err != nil {
			return err
		}
		return hostconfig.Write(args[4], []byte(s), 0644)
	}
	c, err := hostconfig.Load(args[0])
	if err != nil {
		return err
	}
	if action == "nginx-fastcgi-plan" {
		if len(args) != 5 && len(args) != 6 {
			return errors.New("provide settings, dump, old listener, new listener, output and optional release plan")
		}
		b, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		t, err := effective(string(b), c["nginx_main"])
		if err != nil {
			return err
		}
		var release map[string]string
		if len(args) == 6 {
			var paths struct{ Link, Previous, Candidate string }
			err = hostconfig.Read(args[5], &paths)
			release = map[string]string{"link": paths.Link, "previous": paths.Previous, "candidate": paths.Candidate}
			if err != nil {
				return err
			}
		}
		p, err := t.fastcgi(c, args[2], args[3], release)
		if err != nil {
			return err
		}
		return hostconfig.JSON(args[4], p)
	}
	if len(args) != 2 {
		return errors.New("provide settings and destination")
	}
	dump, _, err := run(c, 15*time.Second, "-T", "-c", c["nginx_main"])
	if err != nil {
		return errors.New("Nginx configuration check failed before RUM setup")
	}
	t, err := effective(dump, c["nginx_main"])
	if err != nil {
		return err
	}
	changed := map[string]edit{}
	if err = t.addRUM(c, changed); err != nil {
		return err
	}
	p := t.plan(changed, c["hostname"])
	p.Runtime, err = snapshot(c, t)
	if err != nil {
		return err
	}
	return p.save(args[1])
}

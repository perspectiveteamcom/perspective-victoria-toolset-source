// Package listeners identifies listening processes without reading command-line arguments.
package listeners

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type Owner struct {
	PID, Name string
	Units     []string
}
type Owners map[string][]Owner

func Lookup(port int) Owners {
	owners := Owners{}
	for _, table := range []string{"tcp", "tcp6"} {
		b, err := os.ReadFile("/proc/net/" + table)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			_, hex, ok := strings.Cut(fields[1], ":")
			if !ok {
				continue
			}
			p, err := strconv.ParseInt(hex, 16, 32)
			if err == nil && int(p) == port {
				owners[fields[9]] = nil
			}
		}
	}
	if len(owners) == 0 {
		return owners
	}
	procs, _ := os.ReadDir("/proc")
	for _, p := range procs {
		if _, err := strconv.Atoi(p.Name()); err != nil {
			continue
		}
		root := filepath.Join("/proc", p.Name())
		fds, _ := os.ReadDir(filepath.Join(root, "fd"))
		found := map[string]bool{}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join(root, "fd", fd.Name()))
			if err != nil {
				continue
			}
			if strings.HasPrefix(link, "socket:[") && strings.HasSuffix(link, "]") {
				ino := link[8 : len(link)-1]
				if _, exists := owners[ino]; exists {
					found[ino] = true
				}
			}
		}
		if len(found) == 0 {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(root, "comm"))
		if err != nil {
			continue
		}
		groups, err := os.ReadFile(filepath.Join(root, "cgroup"))
		if err != nil {
			continue
		}
		o := Owner{PID: p.Name(), Name: strings.TrimSpace(string(comm))}
		for _, line := range strings.Split(string(groups), "\n") {
			parts := strings.SplitN(line, ":", 3)
			if len(parts) != 3 {
				continue
			}
			for _, unit := range strings.Split(parts[2], "/") {
				if strings.HasSuffix(unit, ".service") && !slices.Contains(o.Units, unit) {
					o.Units = append(o.Units, unit)
				}
			}
		}
		slices.Sort(o.Units)
		for ino := range found {
			owners[ino] = append(owners[ino], o)
		}
	}
	return owners
}

func (o Owners) All(matches func(Owner) bool) bool {
	if len(o) == 0 {
		return false
	}
	for _, list := range o {
		if len(list) == 0 {
			return false
		}
		for _, process := range list {
			if !matches(process) {
				return false
			}
		}
	}
	return true
}
func (o Owners) String() string {
	var names []string
	for _, list := range o {
		for _, p := range list {
			label := fmt.Sprintf("PID %s %q", p.PID, p.Name)
			if len(p.Units) > 0 {
				label += " (" + strings.Join(p.Units, ", ") + ")"
			}
			names = append(names, label)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) == 0 {
		return "власника не вдалося визначити через /proc"
	}
	return strings.Join(names, "; ")
}

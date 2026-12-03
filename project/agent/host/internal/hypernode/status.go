package hypernode

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type componentStatus struct {
	Program string `json:"program"`
	State   string `json:"state"`
	Detail  string `json:"detail,omitempty"`
}

type statusReport struct {
	Project      string            `json:"project"`
	Root         string            `json:"agent_root"`
	Current      string            `json:"current_release"`
	Releases     []string          `json:"releases"`
	Components   []componentStatus `json:"components"`
	SupervisorOK bool              `json:"supervisor"`
}

// Status reports the installation for this root: active release, kept
// releases, and per-program Supervisor state. Read-only.
func Status(args []string, out io.Writer) error {
	f := flag.NewFlagSet("hypernode status", flag.ContinueOnError)
	root := f.String("root", "", "installed agent root")
	asJSON := f.Bool("json", false, "machine-readable output")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *root == "" || f.NArg() != 0 {
		return errors.New("usage: observability-agent hypernode status --root DIR [--json]")
	}
	link := filepath.Join(*root, currentLink)
	current, err := os.Readlink(link)
	if err != nil {
		return fmt.Errorf("no active installation at %s: %w", *root, err)
	}
	// The supervisor program names embed the project slug.
	project := projectName(*root)
	r := statusReport{Project: project, Root: *root, Current: current}
	releases, err := sortedReleases(filepath.Join(*root, "releases"))
	if err != nil {
		return err
	}
	r.Releases = releases

	features := []string(nil)
	if s, err := LoadSettings(filepath.Join(link)); err == nil {
		r.Project = s.Project
		features = s.Features
	}
	r.SupervisorOK = true
	names := ownedComponents(&lifecycle{Settings: Settings{Project: project, Features: features}, bundle: "", out: out})
	sort.Strings(names)
	for _, name := range names {
		state, err := supervisor("status", Program(project, name))
		c := componentStatus{Program: Program(project, name), State: "unknown", Detail: state}
		if err != nil {
			r.SupervisorOK = false
		}
		for _, known := range []string{"RUNNING", "STOPPED", "FATAL", "BACKOFF", "STARTING", "STOPPING", "EXITED", "UNKNOWN"} {
			if strings.Contains(state, known) {
				c.State = strings.ToLower(known)
				break
			}
		}
		if c.State != "running" {
			r.SupervisorOK = false
		}
		r.Components = append(r.Components, c)
	}
	if *asJSON {
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(data))
		return err
	}
	fmt.Fprintf(out, "%s at %s: release %s\n", r.Project, *root, r.Current)
	fmt.Fprintf(out, "releases: %s\n", strings.Join(r.Releases, ", "))
	for _, c := range r.Components {
		fmt.Fprintf(out, "  %s: %s (%s)\n", c.Program, c.State, c.Detail)
	}
	if !r.SupervisorOK {
		fmt.Fprintln(out, "Some components are not RUNNING.")
	}
	return nil
}

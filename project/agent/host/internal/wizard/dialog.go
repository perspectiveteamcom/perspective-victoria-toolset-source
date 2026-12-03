package wizard

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"victoria/observability-agent/internal/hostconfig"
)

type Wizard struct {
	ctx                 context.Context
	Source, State, Work string
	Config              hostconfig.Settings
	input               *bufio.Reader
	output, log         io.Writer
	inputFile           *os.File
	err                 error
}

func New(source, state, work string, c hostconfig.Settings, in io.Reader, out, log io.Writer) *Wizard {
	w := &Wizard{Source: source, State: state, Work: work, Config: c, input: bufio.NewReader(in), output: out, log: log}
	w.inputFile, _ = in.(*os.File)
	return w
}
func (w *Wizard) say(text string) {
	if w.err == nil {
		_, w.err = fmt.Fprintln(w.output, text)
	}
}
func (w *Wizard) ask(prompt, def string, secret bool) string {
	if w.err != nil {
		return def
	}
	fmt.Fprint(w.output, prompt)
	if !secret && def != "" {
		fmt.Fprintf(w.output, " [%s]", def)
	}
	fmt.Fprint(w.output, ": ")
	if secret && w.inputFile != nil {
		fd := int(w.inputFile.Fd())
		orig, err := unix.IoctlGetTermios(fd, unix.TCGETS)
		if err == nil {
			quiet := *orig
			quiet.Lflag &^= unix.ECHO
			if w.err = unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); w.err != nil {
				return def
			}
			defer unix.IoctlSetTermios(fd, unix.TCSETS, orig)
		}
	}
	line, err := w.input.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		w.err = err
		return def
	}
	if secret {
		fmt.Fprintln(w.output)
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if line == "" {
		return def
	}
	return line
}
func (w *Wizard) field(k, prompt, def string) {
	if v := w.Config[k]; v != "" {
		def = v
	}
	w.Config[k] = w.ask(prompt, def, false)
}
func (w *Wizard) yes(prompt string, defaultYes bool) bool {
	def := "ні"
	if defaultYes {
		def = "так"
	}
	v := strings.ToLower(w.ask(prompt+" (так/ні)", def, false))
	return slices.Contains([]string{"так", "т", "yes", "y"}, v)
}
func (w *Wizard) choice(k, prompt string, yes bool) {
	w.Config[k] = "no"
	if w.yes(prompt, yes) {
		w.Config[k] = "yes"
	}
}
func (w *Wizard) feature(name string) bool {
	c := w.Config
	if name == "traces" {
		return c.Has("otel") || c.Has("traces")
	}
	if name == "otel" {
		return hostconfig.Provider(c) == "otel" && (c.Has("otel") || c.Has("traces"))
	}
	return c.Has(name)
}
func lookup(cmd, def string) string {
	if p, err := exec.LookPath(cmd); err == nil {
		return p
	}
	return def
}
func (w *Wizard) save(path string) error {
	if w.err != nil {
		return w.err
	}
	return hostconfig.JSON(path, w.Config)
}
func (w *Wizard) settingsPath() string { return filepath.Join(w.Work, "settings.json") }

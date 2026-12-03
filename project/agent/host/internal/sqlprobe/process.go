package sqlprobe

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

type process struct {
	cmd  *exec.Cmd
	log  *os.File
	done chan struct{}
}

func start(cmd *exec.Cmd) (*process, error) {
	// Use an unlinked root-owned file. The child cannot reopen it by name and
	// diagnostic output is never forwarded to the user.
	f, err := os.CreateTemp("", "observability-db-probe-*")
	if err != nil {
		return nil, err
	}
	if err = os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	p := &process{cmd, f, make(chan struct{})}
	cmd.Stderr = f
	cmd.Stdout = f
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.SysProcAttr.Pdeathsig = syscall.SIGTERM
	if err = cmd.Start(); err != nil {
		f.Close()
		return nil, err
	}
	go func() { cmd.Wait(); close(p.done) }()
	return p, nil
}
func (p *process) stop() {
	defer p.log.Close()
	select {
	case <-p.done:
		return
	default:
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-p.done:
		return
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		<-p.done
	}
}
func (p *process) diagnostics() string {
	b, _ := io.ReadAll(io.NewSectionReader(p.log, 0, 1<<20))
	return string(b)
}
func (p *process) reason(patterns [][2]string, fallback string) string {
	log := strings.ToLower(p.diagnostics())
	for _, r := range patterns {
		if strings.Contains(log, r[0]) {
			return r[1]
		}
	}
	return fallback
}
func (p *process) wait(ctx context.Context, deadline time.Time, ready func() bool) bool {
	for time.Now().Before(deadline) {
		if ready() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-p.done:
			return ready()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return false
}

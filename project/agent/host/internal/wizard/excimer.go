package wizard

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
	"victoria/observability-agent/internal/journal"
)

func (w *Wizard) buildExcimer(t *transaction, target string) error {
	c := w.Config
	pin := map[string]any{}
	if err := hostconfig.Read(filepath.Join(c["agent_root"], "php-versions.json"), &pin); err != nil {
		return err
	}
	commit, _ := pin["excimer_commit"].(string)
	sha, _ := pin["excimer_sha256"].(string)
	if !regexp.MustCompile("^[a-f0-9]{40}$").MatchString(commit) || !regexp.MustCompile("^[a-f0-9]{64}$").MatchString(sha) {
		return errors.New("invalid pinned Excimer source")
	}
	archive := filepath.Join(w.Work, "excimer.tgz")
	if err := w.download("https://codeload.github.com/wikimedia/php-excimer/tar.gz/"+commit, archive); err != nil {
		return err
	}
	st, err := journal.StateOf(archive)
	if err != nil || st == nil || st.SHA != sha {
		return errors.New("Excimer archive checksum mismatch")
	}
	dir := filepath.Join(w.Work, "excimer-source")
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err = w.run("tar", "-xzf", archive, "-C", dir, "--strip-components=1"); err != nil {
		return err
	}
	for _, args := range [][]string{{c["phpize"]}, {filepath.Join(dir, "configure"), "--with-php-config=" + c["php_config"]}, {"make", "-j2"}} {
		cmd := w.command(args[0], args[1:]...)
		cmd.Dir = dir
		if err = cmd.Run(); err != nil {
			return err
		}
	}
	module := filepath.Join(dir, "modules/excimer.so")
	if err = w.quiet(c["php_bin"], "-n", "-d", "extension="+module, "--ri", "excimer"); err != nil {
		return errors.New("compiled Excimer extension failed the selected CLI ABI check")
	}
	return t.install(module, target, 0755, 0, 0)
}
func (w *Wizard) globalExtensions(t *transaction) error {
	c := w.Config
	if !present(filepath.Join(c["agent_root"], "php-versions.json")) {
		return nil
	}
	active := false
	info, err := w.capture(true, c["fpm_bin"], "-i")
	if err != nil {
		return err
	}
	if w.feature("profiles") {
		out, err := w.capture(true, c["php_bin"], "-r", "echo phpversion($argv[1]) ?: '';", "excimer")
		if err != nil {
			return err
		}
		active = strings.TrimSpace(string(out)) != ""
		if !active {
			if err = w.packages("gcc", "make", "autoconf", "pkg-config", "curl", c["phpize"], c["php_config"]); err != nil {
				return err
			}
			v, err := w.capture(false, c["php_config"], "--version")
			if err != nil || !strings.HasPrefix(string(v), c["php_version"]+".") {
				return errors.New("php-config version differs from PHP")
			}
			dir, err := w.capture(false, c["php_config"], "--extension-dir")
			if err != nil {
				return err
			}
			if err = w.buildExcimer(t, filepath.Join(strings.TrimSpace(string(dir)), "excimer.so")); err != nil {
				return err
			}
		}
	}
	for _, sapi := range []string{"cli", "fpm"} {
		dir := c[sapi+"_ini_dir"]
		if s, err := os.Stat(dir); err != nil || !s.IsDir() {
			return errors.New("PHP ini directory does not exist: " + dir)
		}
		dest := filepath.Join(dir, "99-observability-"+c["project"]+".ini")
		before, err := os.ReadFile(dest)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		enabled := active
		if sapi == "fpm" {
			enabled = moduleLine(string(info), "excimer")
		}
		text := ""
		if w.feature("profiles") && (!enabled || strings.Contains(string(before), "extension=excimer.so")) {
			text = "extension=excimer.so\n"
		}
		src := filepath.Join(w.Work, sapi+"-extensions.ini")
		if err = os.WriteFile(src, []byte(text), 0600); err != nil {
			return err
		}
		if err = t.install(src, dest, 0644, 0, 0); err != nil {
			return err
		}
	}
	if w.feature("profiles") {
		if err = w.quiet(c["php_bin"], "--ri", "excimer"); err != nil {
			return err
		}
		info, err = w.capture(true, c["fpm_bin"], "-i")
		if err != nil || !moduleLine(string(info), "excimer") {
			return errors.New("selected FPM does not load Excimer")
		}
	}
	return nil
}

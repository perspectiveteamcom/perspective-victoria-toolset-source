package wizard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"victoria/observability-agent/internal/fpm"
	"victoria/observability-agent/internal/journal"
)

func (w *Wizard) sharedFPM() (bool, error) {
	c := w.Config
	if !w.fork() || c["fpm_mode"] == "isolated" {
		return false, nil
	}
	path, err := w.dumpFPM()
	if err != nil {
		return false, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	pools := fpm.ApplicationPools(string(b))
	if !slices.Contains(pools, c["fpm_pool"]) {
		return false, errors.New("selected pool is missing from the FPM configuration")
	}
	if len(pools) == 1 && !present(fpm.SharedUnit(c)) {
		return false, nil
	}
	w.say(fmt.Sprintf("Спільна служба %s перезапустить пули %s. Розширення доступне всім пулам. Параметри телеметрії буде записано тільки до пулу %s.", c["fpm_service"], strings.Join(pools, ", "), c["fpm_pool"]))
	return true, nil
}

func (w *Wizard) installSharedFPM(t *transaction) error {
	c := w.Config
	p, err := w.dumpFPM()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	pool := fpm.Pools(string(b), false)[c["fpm_pool"]]
	if pool["chroot"] != "" && pool["chroot"] != "undefined" {
		return errors.New("FPM chroot needs a mapped private probe directory")
	}
	d, err := fpm.Probe(c, pool["listen"])
	if err != nil {
		return err
	}
	var modules []string
	for _, name := range []string{"opentelemetry", "excimer"} {
		if name == "excimer" && !w.feature("profiles") {
			continue
		}
		if v, ok := d[name].(string); ok && v != "" {
			continue
		}
		src := filepath.Join(c["agent_root"], "php-runtime", "otel", "extension", "opentelemetry.so")
		if name == "excimer" {
			src = filepath.Join(c["agent_root"], "php-runtime", "excimer", "excimer.so")
		}
		st, err := journal.StateOf(src)
		if err != nil {
			return err
		}
		if st == nil {
			return fmt.Errorf("missing prepared %s module: %s", name, src)
		}
		if st.UID != 0 || st.Mode&0022 != 0 {
			return fmt.Errorf("prepared module must be root-owned and protected from writes: %s", src)
		}
		dest := filepath.Join(fpm.SharedModuleDir(c), st.SHA, name+".so")
		old, err := journal.StateOf(dest)
		if err != nil {
			return err
		}
		if old == nil {
			if err = t.install(src, dest, 0644, 0, 0); err != nil {
				return err
			}
		} else if old.SHA != st.SHA || old.UID != 0 || old.Mode != 0644 {
			return fmt.Errorf("invalid shared PHP module: %s", dest)
		}
		modules = append(modules, dest)
	}
	unit, err := fpm.SharedStartup(c, modules)
	if err != nil || unit == "" {
		return err
	}
	target := fpm.SharedUnit(c)
	if old, e := os.ReadFile(target); e == nil && string(old) == unit {
		return nil
	}
	path := filepath.Join(w.Work, "shared-fpm.conf")
	if err = os.WriteFile(path, []byte(unit), 0600); err != nil {
		return err
	}
	return t.install(path, target, 0644, 0, 0)
}

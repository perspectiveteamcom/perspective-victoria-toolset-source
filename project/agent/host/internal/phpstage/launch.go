package phpstage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func shellQuote(s string) string {
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_@%+=:,./-", c) {
			continue
		}
		return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
	}
	return s
}

// Historical launchers are compared as data when verifying an existing receipt.
func historicalLaunchers(sapi, fpm string) map[string]string {
	return map[string]string{"run-cli": "#!/bin/sh\nexec env " + shellQuote("PHPRC="+filepath.Join(sapi, "cli/php.ini")) + " " + shellQuote("PHP_INI_SCAN_DIR="+filepath.Join(sapi, "cli/conf.d")) + " \"$@\"\n", "run-fpm": "#!/bin/sh\nexec env " + shellQuote("PHP_INI_SCAN_DIR="+filepath.Join(sapi, "fpm/conf.d")) + " " + shellQuote(fpm) + " -c " + shellQuote(filepath.Join(sapi, "fpm/php.ini")) + " \"$@\"\n"}
}
func (c sapiConfig) launch(path, sapiPath, cliUser, donor string, verify bool) (object, error) {
	c.Kind = "extension"
	sapi, err := absolute(sapiPath)
	if err != nil {
		return nil, err
	}
	runtime, err := absolute(c.Runtime)
	if err != nil {
		return nil, err
	}
	fpm, err := absolute(c.PHP.FPM)
	if err != nil {
		return nil, err
	}
	if _, err := c.sapi(sapiPath, true); err != nil {
		return nil, err
	}
	if _, err := workerAccess(runtime, cliUser); err != nil {
		return nil, err
	}
	if _, err := workerAccess(sapi, cliUser); err != nil {
		return nil, err
	}
	var r object
	if err = readJSON(filepath.Join(sapi, "receipt.json"), &r); err != nil {
		return nil, err
	}
	var dest string
	if verify {
		if !realDir(path) {
			return nil, errors.New("invalid launcher directory")
		}
		dest, err = absolute(path)
	} else {
		dest, err = destination(path)
	}
	if err != nil {
		return nil, err
	}
	receipt := object{"activated": false, "source_effective_verified": false, "runtime_sha256": r["runtime_sha256"], "runtime": runtime, "sapi": sapi, "destination": dest, "worker": c.Worker, "cli_user": cliUser, "read_group": c.ReadGroup}
	config := object{"sapi": sapi, "fpm": fpm}
	if verify {
		entries, err := os.ReadDir(dest)
		if err != nil {
			return nil, err
		}
		for name, mode := range map[string]uint32{".": 0755, "run-cli": 0755, "run-fpm": 0755, "receipt.json": 0600} {
			if !modeOK(filepath.Join(dest, name), name == ".", mode, -1) {
				return nil, errors.New("launcher ownership, permissions or file type changed")
			}
		}
		switch len(entries) {
		case 3:
			for name, expected := range historicalLaunchers(sapi, fpm) {
				data, err := os.ReadFile(filepath.Join(dest, name))
				if err != nil || string(data) != expected {
					return nil, errors.New("historical launcher contents changed")
				}
			}
		case 4:
			var installed object
			cfgPath := filepath.Join(dest, "launch.json")
			if !modeOK(cfgPath, false, 0644, -1) || readJSON(cfgPath, &installed) != nil || !same(config, installed) {
				return nil, errors.New("launcher settings changed")
			}
			sha, err := digest(donor)
			if err != nil {
				return nil, err
			}
			receipt["launcher_sha256"] = sha
			for _, name := range []string{"run-cli", "run-fpm"} {
				s, err := digest(filepath.Join(dest, name))
				if err != nil || s != sha {
					return nil, errors.New("launcher executable changed")
				}
			}
		default:
			return nil, errors.New("launcher directory contents changed")
		}
		var installed object
		if err = readJSON(filepath.Join(dest, "receipt.json"), &installed); err != nil {
			return nil, err
		}
		if !same(installed, receipt) {
			return nil, errors.New("launcher receipt changed")
		}
		receipt["verified"] = true
		return receipt, nil
	}
	sha, err := digest(donor)
	if err != nil {
		return nil, err
	}
	receipt["launcher_sha256"] = sha
	err = stageDir(dest, 0755, func(root string) error {
		data, err := os.ReadFile(donor)
		if err != nil {
			return err
		}
		if err = writeFile(filepath.Join(root, "run-cli"), data, 0755); err != nil {
			return err
		}
		if err = os.Link(filepath.Join(root, "run-cli"), filepath.Join(root, "run-fpm")); err != nil {
			return err
		}
		cfg := filepath.Join(root, "launch.json")
		if err = writeJSON(cfg, config); err != nil {
			return err
		}
		if err = os.Chmod(cfg, 0644); err != nil {
			return err
		}
		return writeJSON(filepath.Join(root, "receipt.json"), receipt)
	})
	return receipt, err
}

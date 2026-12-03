package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

type launchConfig struct {
	SAPI string `json:"sapi"`
	FPM  string `json:"fpm"`
}

func private(exe, mode string, args []string) error {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "launch.json"))
	if err != nil {
		return err
	}
	var c launchConfig
	if err = json.Unmarshal(data, &c); err != nil {
		return err
	}
	if !filepath.IsAbs(c.SAPI) || !filepath.IsAbs(c.FPM) {
		return errors.New("invalid private PHP launcher settings")
	}
	sapi := "cli"
	if mode == "run-fpm" {
		sapi = "fpm"
		args = append([]string{c.FPM, "-c", filepath.Join(c.SAPI, sapi, "php.ini")}, args...)
	} else {
		if len(args) == 0 {
			return errors.New("usage: run-cli COMMAND [ARG ...]")
		}
		if err = os.Setenv("PHPRC", filepath.Join(c.SAPI, sapi, "php.ini")); err != nil {
			return err
		}
	}
	if err = os.Setenv("PHP_INI_SCAN_DIR", filepath.Join(c.SAPI, sapi, "conf.d")); err != nil {
		return err
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, args, os.Environ())
}

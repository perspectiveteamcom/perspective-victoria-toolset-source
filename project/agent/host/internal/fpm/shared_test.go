package fpm

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"victoria/observability-agent/internal/hostconfig"
)

func TestSharedFPMStartup(t *testing.T) {
	c := hostconfig.Settings{"fpm_service": "php8.2-fpm.service", "fpm_bin": "/usr/sbin/php-fpm8.2", "fpm_config": "/etc/php/8.2/fpm/php-fpm.conf"}
	args := []string{c["fpm_bin"], "--nodaemonize", "--fpm-config", c["fpm_config"]}
	show := func(args []string) string {
		return "{ path=" + args[0] + " ; argv[]=" + strings.Join(args, " ") + " ; ignore_errors=no ; }"
	}
	mod := func(name string) string {
		return filepath.Join(SharedModuleDir(c), strings.Repeat("a", 64), name+".so")
	}
	otel, excimer := mod("opentelemetry"), mod("excimer")
	first, err := sharedStartup(c, show(args), nil, []string{otel})
	if err != nil {
		t.Fatal(err)
	}
	configured := append(slices.Clone(args), "-d", "extension="+otel)
	if first != serviceOverride(configured) {
		t.Fatal(first)
	}
	second, err := sharedStartup(c, show(configured), []byte(first), nil)
	if err != nil || second != first {
		t.Fatalf("repeated finish: %s, %v", second, err)
	}
	withProfiles, err := sharedStartup(c, show(configured), []byte(first), []string{excimer})
	if err != nil || withProfiles != serviceOverride(append(configured, "-d", "extension="+excimer)) {
		t.Fatalf("second pool: %s, %v", withProfiles, err)
	}
	if _, err = sharedStartup(c, show(configured), []byte("operator edit"), nil); err == nil {
		t.Fatal("overwrote custom drop-in")
	}
	if _, err = sharedStartup(c, show(args), nil, []string{"/tmp/unmanaged.so"}); err == nil {
		t.Fatal("accepted a non-managed startup module")
	}
	if _, err = sharedStartup(c, show(append(args, "-c", "/project/other/php.ini")), nil, []string{otel}); err == nil {
		t.Fatal("accepted a different project's private runtime")
	}
}

func TestApplicationPools(t *testing.T) {
	dump := "[global]\n[hal18_stg]\nlisten = /stage.sock\n[hal18_prod]\nlisten = /prod.sock\n[www]\nlisten = /www.sock\n"
	if got := ApplicationPools(dump); !slices.Equal(got, []string{"hal18_prod", "hal18_stg", "www"}) {
		t.Fatal(got)
	}
}

package provision

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
)

func fallback(c settings, key, def string) string {
	if x, ok := c[key]; ok {
		return x
	}
	return def
}
func stageCopy(source, dir string, old, c settings) error {
	type mapping struct{ from, to string }
	var paths []mapping
	for _, key := range []string{"agent_root", "state_root", "log_root"} {
		paths = append(paths, mapping{old[key], c[key]})
	}
	sort.SliceStable(paths, func(i, j int) bool { return len(paths[i].from) > len(paths[j].from) })
	return filepath.WalkDir(source, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dest := filepath.Join(dir, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() && !d.IsDir() {
			return errors.New("bundle contains a link or special file: " + path)
		}
		// Never copy a running PHP generation or a local updater backup into a fresh installation.
		top, _, _ := strings.Cut(rel, string(filepath.Separator))
		if top == "php-runtime" || strings.HasPrefix(top, ".setup-before-update-") || strings.HasPrefix(top, ".setup-before-nginx-fix.") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() && (rel == "rum-gateway.py" || rel == "profile-gateway.py" || rel == "cron-db-password") {
			return nil
		}
		if d.IsDir() {
			return os.Mkdir(dest, 0700)
		}
		mode := info.Mode().Perm()
		suffix := filepath.Ext(path)
		rewrite := top != "bin" && !strings.HasPrefix(d.Name(), "setup") && slices.Contains(strings.Fields(".json .yaml .yml .env .conf .ini .service .sh"), suffix)
		if !rewrite {
			src, err := os.Open(path)
			if err != nil {
				return err
			}
			defer src.Close()
			f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, src)
			if err = errors.Join(err, f.Chmod(mode), f.Close()); err != nil {
				return err
			}
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		value := string(b)
		for _, p := range paths {
			if p.from != "" {
				value = strings.ReplaceAll(value, p.from, p.to)
			}
		}
		if suffix == ".service" {
			for _, name := range []string{"rum-gateway", "profile-gateway"} {
				oldPath := filepath.Join(c["agent_root"], name+".py")
				if !strings.Contains(value, oldPath) {
					continue
				}
				st, e := os.Lstat(filepath.Join(source, name))
				if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
					return errors.New("regenerate the native bundle or install the Go setup update before preparing gateways")
				}
				pattern := regexp.MustCompile("(?m)^ExecStart=[^\\s]+ " + regexp.QuoteMeta(oldPath) + "$")
				if !pattern.MatchString(value) {
					return errors.New("custom gateway command needs review before migration")
				}
				value = pattern.ReplaceAllLiteralString(value, "ExecStart="+filepath.Join(c["agent_root"], name))
			}

			if d.Name() == "observability-"+c["project"]+"-fpm.service" {
				value = strings.ReplaceAll(value, " --phpfpm.scrape-uri=${PHP_FPM_SCRAPE_URI}", "")
			}
			value = strings.NewReplacer(old["bin_dir"]+"/", c["bin_dir"]+"/", "User="+fallback(old, "agent_user", "observability")+"\n", "User="+c["agent_user"]+"\n", "Group="+fallback(old, "agent_group", "observability")+"\n", "Group="+c["agent_group"]+"\n").Replace(value)
			value = regexp.MustCompile(`(?m)^(?:StateDirectory.*|ReadWritePaths=.*)\n`).ReplaceAllString(value, "")
			value = strings.NewReplacer("ProtectSystem=strict\n", "ProtectSystem=strict\nReadWritePaths="+c["state_root"]+"\n", "127.0.0.1:"+fallback(old, "vmagent_port", "8429"), "127.0.0.1:"+c["vmagent_port"], "GATEWAY_LISTEN_PORT="+fallback(old, "rum_port", "8081"), "GATEWAY_LISTEN_PORT="+c["rum_port"], "GATEWAY_LISTEN_PORT="+fallback(old, "profiles_port", "8082"), "GATEWAY_LISTEN_PORT="+c["profiles_port"]).Replace(value)
		}
		return hostconfig.Write(dest, []byte(value), mode)
	})
}
func stageEnv(dir string, c settings) error {
	path := filepath.Join(dir, "php.env")
	env, err := hostconfig.EnvironmentFile(path)
	if err != nil {
		return err
	}
	old := filepath.Join(dir, "request-otel.env")
	extra, err := hostconfig.EnvironmentFile(old)
	if err == nil {
		for _, k := range extra.Keys {
			env.Set(k, extra.Values[k])
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	env.Set("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:"+c["collector_port"])
	env.Set("OTEL_RESOURCE_ATTRIBUTES", regexp.MustCompile(`service\.instance\.id=[^,]+`).ReplaceAllString(env.Values["OTEL_RESOURCE_ATTRIBUTES"], "service.instance.id="+c["node"]))
	env.Set("OBSERVABILITY_PROFILING_ENDPOINT", "http://127.0.0.1:"+c["profiles_port"]+"/v1/profiles")
	if v, ok := env.Values["OTEL_EXPORTER_ZIPKIN_ENDPOINT"]; ok {
		env.Set("OTEL_EXPORTER_ZIPKIN_ENDPOINT", strings.ReplaceAll(v, ":9411/", ":"+c["zipkin_port"]+"/"))
	}
	if err = hostconfig.Write(path, []byte(env.String()), 0644); err != nil {
		return err
	}
	for _, p := range []string{old, filepath.Join(dir, "run-with-request-otel")} {
		if err = os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	path = filepath.Join(dir, "agent.env")
	env, err = hostconfig.EnvironmentFile(path)
	if err != nil {
		return err
	}
	env.Set("OBSERVABILITY_NODE", c["node"])
	env.Set("COLLECTOR_ENDPOINT", "http://127.0.0.1:"+c["collector_port"])
	env.Set("RUM_ALLOWED_ORIGINS", "https://"+c["hostname"])
	return hostconfig.Write(path, []byte(env.String()), 0640)
}

func Stage(source, dest string, c settings) (err error) {
	if err = Validate(c); err != nil {
		return err
	}
	old, err := hostconfig.Initial(source)
	if err != nil {
		return err
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return err
	}
	target, err := hostconfig.Resolve(dest)
	if err != nil {
		return err
	}
	if under(target, source) {
		return errors.New("staging directory must be outside bundle")
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dest)
		}
	}()
	if err = stageCopy(source, dest, old, c); err != nil {
		return err
	}
	if err = collectorConfig(dest, c); err != nil {
		return err
	}
	if err = stageEnv(dest, c); err != nil {
		return err
	}
	if err = scrapeConfig(dest, c); err != nil {
		return err
	}
	var manifest map[string]any
	path := filepath.Join(dest, "deployment.json")
	if err = hostconfig.Read(path, &manifest); err != nil {
		return err
	}
	zone := "observability_rum_" + strings.ReplaceAll(c["project"], "-", "_")
	oldzone := "observability_rum"
	if _, ok := manifest["state_root"]; ok {
		oldzone = zone
	}
	for _, name := range []string{"nginx-rum.conf", "nginx-http.conf"} {
		p := filepath.Join(dest, name)
		b, e := os.ReadFile(p)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return e
		}
		body := strings.NewReplacer("127.0.0.1:"+fallback(old, "rum_port", "8081"), "127.0.0.1:"+c["rum_port"], oldzone, zone).Replace(string(b))
		if err = os.WriteFile(p, []byte(body), 0600); err != nil {
			return err
		}
	}
	for _, key := range strings.Fields("agent_root magento_root node hostname php_version state_root bin_dir log_root python_bin agent_user agent_group collector_port metrics_port vmagent_port health_port rum_port profiles_port zipkin_port") {
		if v, ok := c[key]; ok {
			manifest[key] = v
		}
	}
	return hostconfig.JSON(path, manifest)
}

package phpstage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type distroLock struct {
	Provider, Version string
	Artifact          struct {
		SHA                string `json:"sha256"`
		Content            string `json:"content_sha256"`
		Count              int    `json:"content_file_count"`
		Architecture, Libc string
	}
}

func (l distroLock) platform() error {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if arch != l.Artifact.Architecture {
		return errors.New("artifact architecture differs from host")
	}
	name, _, err := invoke("", nil, 5*time.Second, "getconf", "GNU_LIBC_VERSION")
	if err != nil || !strings.HasPrefix(name, l.Artifact.Libc+" ") {
		return errors.New("artifact libc differs from host")
	}
	return nil
}
func (l distroLock) matches(t tree) bool {
	return t.Upstream == l.Artifact.Content && t.UpstreamFiles == l.Artifact.Count
}
func inactive(hash, version string) object {
	return object{"verified": true, "activated": false, "tree_sha256": hash, "version": version, "worker_access_verified": false}
}
func addWorker(result object, root, worker string) (object, error) {
	if worker != "" {
		uid, err := workerAccess(root, worker)
		if err != nil {
			return nil, err
		}
		result["worker_access_verified"] = true
		result["worker_uid"] = uid
	}
	return result, nil
}
func verifyDistro(path string, p phpBinaries, l distroLock, worker string) (object, error) {
	var r object
	if !realDir(path) || !filepath.IsAbs(path) {
		return nil, errors.New("staged runtime must be an absolute directory")
	}
	if err := readJSON(filepath.Join(path, "receipt.json"), &r); err != nil {
		return nil, err
	}
	if r["provider"] != l.Provider || r["version"] != l.Version || r["artifact_sha256"] != l.Artifact.SHA || r["activated"] != false || r["fpm_loader_verified"] != true {
		return nil, errors.New("receipt does not match the pinned distro")
	}
	version, _ := r["php"].(string)
	if !slices.Contains([]string{"8.1", "8.2", "8.3"}, version) {
		return nil, errors.New("unsupported PHP distro version")
	}
	resolved, err := absolute(path)
	if err != nil || r["destination"] != resolved {
		return nil, errors.New("staged runtime was moved")
	}
	ini, err := os.ReadFile(filepath.Join(path, "otel-distro.ini"))
	if err != nil || string(ini) != distroINI(resolved) {
		return nil, errors.New("staged PHP configuration changed")
	}
	if err = l.platform(); err != nil {
		return nil, err
	}
	for key, file := range map[string]string{"cli_binary": p.CLI, "fpm_binary": p.FPM} {
		v, err := identity(file)
		if err != nil {
			return nil, err
		}
		if !same(v, r[key]) {
			return nil, errors.New("PHP binary changed since staging")
		}
	}
	t, err := runtimeTree(path)
	if err != nil {
		return nil, err
	}
	if !l.matches(t) || !same(t, r["tree"]) {
		return nil, errors.New("staged runtime contents changed")
	}
	out := inactive(t.SHA, l.Version)
	out["php"] = version
	return addWorker(out, path, worker)
}
func stageDistro(archive, path string, p phpBinaries, l distroLock) (object, error) {
	dest, err := destination(path)
	if err != nil {
		return nil, err
	}
	if !regular(archive) {
		return nil, errors.New("expected a regular distro artifact")
	}
	sum, err := digest(archive)
	if err != nil || sum != l.Artifact.SHA {
		return nil, errors.New("OpenTelemetry distro artifact checksum mismatch")
	}
	if err = l.platform(); err != nil {
		return nil, err
	}
	env := distroEnv()
	receipt, err := p.inspect(env)
	if err != nil {
		return nil, err
	}
	err = stageDir(dest, 0755, func(root string) error {
		if _, _, err := invoke("", nil, time.Minute, "dpkg-deb", "-x", archive, root); err != nil {
			return err
		}
		loader := filepath.Join(root, upstream, "opentelemetry_php_distro_loader.so")
		bootstrap := filepath.Join(root, upstream, "php/bootstrap_php_part.php")
		if !regular(loader) || !regular(bootstrap) {
			return errors.New("unexpected artifact layout")
		}
		options := []string{"-n", "-d", "extension=" + loader, "-d", "opentelemetry_distro.bootstrap_php_part_file=" + bootstrap}
		probe := `echo json_encode(["php"=>PHP_MAJOR_VERSION.".".PHP_MINOR_VERSION,"distro"=>phpversion("opentelemetry_distro"),"otel"=>phpversion("opentelemetry"),"hook"=>function_exists("OpenTelemetry\\Instrumentation\\hook")]);`
		data, _, err := invoke("", env, 30*time.Second, p.CLI, append(slices.Clone(options), "-r", probe)...)
		if err != nil {
			return err
		}
		var info struct {
			PHP, Distro string
			Hook        bool
		}
		if json.Unmarshal([]byte(data), &info) != nil || !slices.Contains([]string{"8.1", "8.2", "8.3"}, info.PHP) || info.Distro != l.Version || !info.Hook {
			return errors.New("PHP runtime differs from tested distro build")
		}
		mods, _, err := invoke("", env, 30*time.Second, p.FPM, append(options, "-m")...)
		if err != nil {
			return err
		}
		names := strings.Fields(mods)
		if !slices.Contains(names, "opentelemetry") || !slices.Contains(names, "opentelemetry_distro") {
			return errors.New("staged loader failed PHP-FPM verification")
		}
		if err = writeFile(filepath.Join(root, "otel-distro.ini"), []byte(distroINI(dest)), 0644); err != nil {
			return err
		}
		t, err := runtimeTree(root)
		if err != nil {
			return err
		}
		if !l.matches(t) {
			return errors.New("extracted distro contents differ from pinned artifact")
		}
		for k, v := range (object{"provider": l.Provider, "version": l.Version, "php": info.PHP, "artifact_sha256": sum, "activated": false, "fpm_loader_verified": true, "worker_access_verified": false, "destination": dest, "tree": t}) {
			receipt[k] = v
		}
		return writeJSON(filepath.Join(root, "receipt.json"), receipt)
	})
	return receipt, err
}

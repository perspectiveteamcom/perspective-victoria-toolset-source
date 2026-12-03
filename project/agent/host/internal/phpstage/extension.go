package phpstage

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type extensionLock struct {
	Version string
	SHA     string `json:"sha256"`
}

func verifyExtension(dir string, p phpBinaries, l extensionLock, worker string) (object, error) {
	if !simple.MatchString(dir) || !modeOK(dir, true, 0755, -1) || !modeOK(filepath.Join(dir, "receipt.json"), false, 0600, -1) || !modeOK(filepath.Join(dir, "opentelemetry.so"), false, 0644, -1) {
		return nil, errors.New("candidate ownership, permissions or file type changed")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 {
		return nil, errors.New("candidate contents changed")
	}
	var receipt object
	if err = readJSON(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
		return nil, err
	}
	hash, err := digest(filepath.Join(dir, "opentelemetry.so"))
	if err != nil {
		return nil, err
	}
	path, err := absolute(dir)
	if err != nil {
		return nil, err
	}
	identity, err := p.inspect(buildEnv())
	if err != nil {
		return nil, err
	}
	for k, v := range (object{"provider": "pecl-opentelemetry", "version": l.Version, "source_sha256": l.SHA, "extension_sha256": hash, "destination": path, "activated": false}) {
		identity[k] = v
	}
	for k, v := range identity {
		if !same(v, receipt[k]) {
			return nil, errors.New("candidate identity changed since build: " + k)
		}
	}
	return addWorker(inactive(hash, l.Version), dir, worker)
}
func extractSource(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	r := tar.NewReader(gz)
	var total int64
	for index := 0; ; index++ {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		total += h.Size
		if index >= 2000 || total > 16<<20 {
			return errors.New("source archive exceeds build limits")
		}
		if !filepath.IsLocal(h.Name) || slices.Contains(strings.Split(h.Name, "/"), "..") {
			return errors.New("invalid source archive path")
		}
		path := filepath.Join(dir, h.Name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err = os.MkdirAll(path, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				return err
			}
			file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(h.Mode)&0755)
			if err != nil {
				return err
			}
			_, err = io.CopyN(file, r, h.Size)
			if err = errors.Join(err, file.Close()); err != nil {
				return err
			}
		default:
			return errors.New("unexpected source archive member")
		}
	}
}
func buildExtension(archive, path, phpize, phpConfig string, p phpBinaries, l extensionLock) (object, error) {
	if !regular(archive) {
		return nil, errors.New("expected a regular extension archive")
	}
	sha, err := digest(archive)
	if err != nil || sha != l.SHA {
		return nil, errors.New("extension source archive checksum mismatch")
	}
	dest, err := destination(path)
	if err != nil {
		return nil, err
	}
	env := buildEnv()
	r, err := p.inspect(env)
	if err != nil {
		return nil, err
	}
	build := r["php_build"].(map[string]string)
	version := build["PHP Version"]
	if !slices.ContainsFunc([]string{"8.1.", "8.2.", "8.3.", "8.4."}, func(prefix string) bool { return strings.HasPrefix(version, prefix) }) {
		return nil, errors.New("unsupported PHP version for extension build")
	}
	config, _, err := invoke("", env, 30*time.Second, phpConfig, "--version")
	if err != nil || strings.TrimSpace(config) != version {
		return nil, errors.New("php-config version differs from CLI/FPM")
	}
	temp, err := os.MkdirTemp(filepath.Dir(dest), ".otel-ext-build-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	env = append(env, "HOME="+temp)
	if err = extractSource(archive, temp); err != nil {
		return nil, err
	}
	source := filepath.Join(temp, "opentelemetry-"+l.Version)
	for _, cmd := range [][]string{{phpize}, {"./configure", "--with-php-config=" + phpConfig}, {"make", "-j2"}} {
		if _, _, err := invoke(source, env, 10*time.Minute, cmd[0], cmd[1:]...); err != nil {
			return nil, err
		}
	}
	ext := filepath.Join(source, "modules/opentelemetry.so")
	if !regular(ext) {
		return nil, errors.New("build did not produce a regular extension")
	}
	probe := `echo json_encode(["version"=>phpversion("opentelemetry"),"hook"=>function_exists("OpenTelemetry\\Instrumentation\\hook")]);`
	out, stderr, err := invoke("", env, 30*time.Second, p.CLI, "-n", "-d", "extension="+ext, "-r", probe)
	var info object
	if err != nil || stderr != "" || json.Unmarshal([]byte(out), &info) != nil || !same(info, object{"version": l.Version, "hook": true}) {
		return nil, errors.New("built extension failed CLI verification")
	}
	mods, stderr, err := invoke("", env, 30*time.Second, p.FPM, "-n", "-d", "extension="+ext, "-m")
	if err != nil || stderr != "" || !slices.Contains(strings.Fields(mods), "opentelemetry") {
		return nil, errors.New("built extension failed FPM verification")
	}
	err = stageDir(dest, 0755, func(root string) error {
		data, err := os.ReadFile(ext)
		if err != nil {
			return err
		}
		path := filepath.Join(root, "opentelemetry.so")
		if err = writeFile(path, data, 0644); err != nil {
			return err
		}
		hashed, err := digest(path)
		if err != nil {
			return err
		}
		for k, v := range (object{"provider": "pecl-opentelemetry", "version": l.Version, "source_sha256": l.SHA, "extension_sha256": hashed, "destination": dest, "activated": false, "production_compatible": false}) {
			r[k] = v
		}
		return writeJSON(filepath.Join(root, "receipt.json"), r)
	})
	return r, err
}

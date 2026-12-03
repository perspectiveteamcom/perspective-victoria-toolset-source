package jaeger

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"

	"victoria/internal/checkout"
)

type release struct{ Version, URL, SHA256 string }

func Run(args []string) error {
	flags := flag.NewFlagSet("prepare-jaeger", flag.ContinueOnError)
	destination := flags.String("destination", "", "separate UI asset directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected argument to prepare-jaeger")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	if *destination == "" {
		*destination = filepath.Join(root, ".local", "jaeger")
	}
	return prepare(filepath.Join(root, "central", "jaeger"), *destination)
}

func prepare(base, target string) error {
	data, err := os.ReadFile(filepath.Join(base, "releases.json"))
	if err != nil {
		return err
	}
	var releases struct{ UI release }
	if err = json.Unmarshal(data, &releases); err != nil {
		return err
	}
	var wanted any
	if err = json.Unmarshal(data, &wanted); err != nil {
		return err
	}
	if err = os.MkdirAll(target, 0755); err != nil {
		return err
	}
	// Serialize concurrent upgrades, including the check for an existing release.
	dir, err := os.Open(target)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	marker := filepath.Join(target, "releases.json")
	var installed any
	if readJSON(marker, &installed) == nil && reflect.DeepEqual(wanted, installed) {
		if info, err := os.Stat(filepath.Join(target, "ui", "index.html")); err == nil && info.Mode().IsRegular() {
			fmt.Println("Jaeger UI assets already prepared.")
			return nil
		}
	}
	stage, err := os.MkdirTemp(target, ".prepare-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "ui.archive")
	if err = download(archive, releases.UI); err != nil {
		return err
	}
	ui := filepath.Join(stage, "ui")
	if err = unpack(archive, ui); err != nil {
		return err
	}
	if err = patchUI(base, ui); err != nil {
		return err
	}
	if err = filepath.WalkDir(ui, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(path, 0755)
		}
		return os.Chmod(path, 0644)
	}); err != nil {
		return err
	}
	newMarker := filepath.Join(stage, "releases.json")
	if err = os.WriteFile(newMarker, data, 0644); err != nil {
		return err
	}
	live := filepath.Join(target, "ui")
	previous := live + ".previous"
	moved := false
	if _, err := os.Lstat(live); err == nil {
		if err = os.RemoveAll(previous); err != nil {
			return err
		}
		if err = os.Rename(live, previous); err != nil {
			return err
		}
		moved = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if err = os.Rename(ui, live); err != nil {
		if moved {
			return errors.Join(err, os.Rename(previous, live))
		}
		return err
	}
	if err = os.Rename(newMarker, marker); err != nil {
		return err
	}
	fmt.Println("Prepared Jaeger UI", releases.UI.Version)
	return nil
}

func download(path string, r release) error {
	client := http.Client{Timeout: 60 * time.Second}
	resp, err := client.Get(r.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Jaeger archive request returned %s", resp.Status)
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, hash), resp.Body)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != r.SHA256 {
		return errors.New("checksum mismatch for Jaeger UI")
	}
	return nil
}

func unpack(path, ui string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gz.Close()
	reader := tar.NewReader(gz)
	for {
		h, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name, ok := strings.CutPrefix(h.Name, "packages/jaeger-ui/build/")
		if !ok || name == "" {
			continue
		}
		if !filepath.IsLocal(name) {
			return errors.New("invalid Jaeger archive path")
		}
		target := filepath.Join(ui, name)
		if h.Typeflag == tar.TypeDir {
			if err = os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if h.Typeflag != tar.TypeReg {
			return fmt.Errorf("unexpected archive member %s", name)
		}
		if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, reader)
		if err = errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
}

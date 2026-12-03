package phpstage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const upstream = "opt/opentelemetry/php/distro/"

type tree struct {
	SHA           string `json:"sha256"`
	Files         int    `json:"file_count"`
	Upstream      string `json:"upstream_sha256"`
	UpstreamFiles int    `json:"upstream_file_count"`
}

func runtimeTree(root string) (tree, error) {
	if !realDir(root) {
		return tree{}, errors.New("staged runtime must be a real directory")
	}
	full := sha256.New()
	content := sha256.New()
	result := tree{}
	// WalkDir visits sorted path components, matching sorted pathlib.Path values.
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("symbolic link in staged runtime")
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "receipt.json" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		meta := fmt.Sprintf("%d:%d:%04o", st.Uid, st.Gid, st.Mode&07777)
		if d.IsDir() {
			if !strings.HasPrefix(rel, upstream) && !slices.Contains([]string{".", "opt", "opt/opentelemetry", "opt/opentelemetry/php", "opt/opentelemetry/php/distro"}, rel) {
				return errors.New("unexpected runtime directory")
			}
			fmt.Fprintf(full, "d\x00%s\x00%s\n", rel, meta)
			return nil
		}
		if !info.Mode().IsRegular() || rel != "otel-distro.ini" && !strings.HasPrefix(rel, upstream) {
			return errors.New("unexpected staged runtime file")
		}
		h, err := digest(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(full, "f\x00%s\x00%s\x00%s\n", rel, meta, h)
		result.Files++
		if name, ok := strings.CutPrefix(rel, upstream); ok {
			fmt.Fprintf(content, "%s\x00%s\n", name, h)
			result.UpstreamFiles++
		}
		return nil
	})
	result.SHA = fmt.Sprintf("%x", full.Sum(nil))
	result.Upstream = fmt.Sprintf("%x", content.Sum(nil))
	return result, err
}
func distroINI(path string) string {
	return "extension=" + filepath.Join(path, upstream, "opentelemetry_php_distro_loader.so") + "\nopentelemetry_distro.bootstrap_php_part_file=" + filepath.Join(path, upstream, "php/bootstrap_php_part.php") + "\n"
}

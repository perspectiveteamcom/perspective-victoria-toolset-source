package tenant

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"syscall"
	"time"

	"victoria/internal/checkout"
)

const statsPath = "/metrics/select/logsql/(stats_query|stats_query_range)"

var accountHeader = regexp.MustCompile(`^AccountID:\s*[0-9]+$`)
var projectHeader = regexp.MustCompile(`^ProjectID:\s*[0-9]+$`)

func statsRoutes(routes []object) ([]object, error) {
	source := -1
	for i, r := range routes {
		paths, err := stringsOf(r["src_paths"])
		if err != nil {
			return nil, err
		}
		if slices.Contains(paths, "/logs/select/.*") || slices.Contains(paths, "/logs/select/logsql/.*") {
			if source >= 0 {
				return nil, errors.New("ambiguous log read route")
			}
			source = i
		}
	}
	if source < 0 {
		return nil, errors.New("selected user has no supported log route")
	}
	src := routes[source]
	headers, err := stringsOf(src["headers"])
	if err != nil {
		return nil, err
	}
	expected := fixedRoute([]any{statsPath}, "http://victorialogs:9428", "1", src["headers"])
	if src["url_prefix"] != expected["url_prefix"] || src["drop_src_path_prefix_parts"] != expected["drop_src_path_prefix_parts"] || len(headers) != 2 || !slices.ContainsFunc(headers, accountHeader.MatchString) || !slices.ContainsFunc(headers, projectHeader.MatchString) {
		return nil, errors.New("nonstandard log route or tenant headers")
	}
	existing := -1
	for i, r := range routes {
		paths, _ := stringsOf(r["src_paths"])
		for _, p := range paths {
			re, err := regexp.Compile("^(?:" + p + ")$")
			if err != nil {
				return nil, errors.New("unrecognized route pattern")
			}
			if re.MatchString("/metrics/select/logsql/stats_query") || re.MatchString("/metrics/select/logsql/stats_query_range") {
				if existing >= 0 {
					return nil, errors.New("overlapping log statistics routes")
				}
				existing = i
				break
			}
		}
	}
	if existing >= 0 {
		if existing == source {
			paths, _ := stringsOf(src["src_paths"])
			if !slices.Contains(paths, statsPath) {
				return nil, errors.New("custom log statistics route")
			}
		} else if existing > source || !reflect.DeepEqual(routes[existing], expected) {
			return nil, errors.New("custom log statistics route or precedence")
		}
		return nil, nil
	}
	return slices.Insert(routes, source, expected), nil
}

func LogStats(args []string) error {
	selected := map[string]bool{}
	flags := flag.NewFlagSet("enable-log-stats", flag.ContinueOnError)
	flags.Func("project", "project slug (repeatable)", func(s string) error {
		if !validSlug.MatchString(s) {
			return errors.New("invalid project slug")
		}
		selected[s+"-read"] = false
		return nil
	})
	apply := flags.Bool("apply", false, "apply the verified change")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(selected) == 0 || flags.NArg() != 0 {
		return errors.New("usage: enable-log-stats --project SLUG [--apply]")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "secrets")
	lock, err := lockPreview(filepath.Join(dir, "tenant.lock"), *apply)
	if err != nil {
		return err
	}
	if lock != nil {
		defer lock.Close()
	}
	path := filepath.Join(dir, "auth.yml")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("expected a regular auth file")
	}
	original, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	data, changed, err := transform(original, func(u object, routes []object) ([]object, error) {
		name, _ := u["name"].(string)
		seen, ok := selected[name]
		if !ok {
			return nil, nil
		}
		if seen {
			return nil, errors.New("duplicate selected read user")
		}
		selected[name] = true
		return statsRoutes(routes)
	})
	if err != nil {
		return err
	}
	for _, found := range selected {
		if !found {
			return errors.New("selected project read user missing")
		}
	}
	if !*apply {
		fmt.Println("Preview: would update", changed, "tenant read routes.")
		return nil
	}
	if changed > 0 {
		backup := filepath.Join(dir, fmt.Sprintf("auth-before-log-stats-%d.json", time.Now().UnixNano()))
		if err = create(backup, original); err != nil {
			return err
		}
		if err = publishStats(path, f, info, original, data); err != nil {
			return err
		}
		fmt.Println("Private backup:", backup)
		fmt.Println("Recreate vmauth to pick up its replacement file bind mount.")
	}
	fmt.Println("Updated", changed, "tenant read routes.")
	return nil
}

func publishStats(path string, opened *os.File, info os.FileInfo, original, data []byte) error {
	dir := filepath.Dir(path)
	stage, err := os.CreateTemp(dir, ".auth-log-stats-")
	if err != nil {
		return err
	}
	defer os.Remove(stage.Name())
	defer stage.Close()
	if _, err = stage.Write(data); err != nil {
		return err
	}
	owner := info.Sys().(*syscall.Stat_t)
	si, err := stage.Stat()
	if err != nil {
		return err
	}
	st := si.Sys().(*syscall.Stat_t)
	if st.Uid != owner.Uid || st.Gid != owner.Gid {
		if err = stage.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	if err = stage.Chmod(info.Mode()); err != nil {
		return err
	}
	if err = stage.Sync(); err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if _, err = opened.Seek(0, 0); err != nil {
		return err
	}
	check, err := io.ReadAll(opened)
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) || !bytes.Equal(original, check) {
		return errors.New("authorization file changed during preparation")
	}
	if err = os.Rename(stage.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

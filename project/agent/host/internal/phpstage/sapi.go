package phpstage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
)

type sapiConfig struct {
	Runtime, Kind, ConfigRoot, Worker, ReadGroup, DistroLock, ExtensionLock string
	PHP                                                                     phpBinaries
	Sources                                                                 []sapiSource
}
type snapshot struct {
	receipt           object
	copies            map[string][]byte
	tree              map[string]string
	gid               int
	dirMode, fileMode os.FileMode
}

func (c sapiConfig) snapshot(dest string) (snapshot, error) {
	runtime, err := absolute(c.Runtime)
	if err != nil {
		return snapshot{}, err
	}
	root, err := absolute(c.ConfigRoot)
	if err != nil || !realDir(root) {
		return snapshot{}, errors.New("select existing PHP configuration root")
	}
	var v object
	loader := distroINI(runtime)
	provider := "pecl-opentelemetry"
	switch c.Kind {
	case "extension":
		var lock extensionLock
		if err := readJSON(c.ExtensionLock, &lock); err != nil {
			return snapshot{}, err
		}
		v, err = verifyExtension(c.Runtime, c.PHP, lock, c.Worker)
		loader = "extension=" + filepath.Join(runtime, "opentelemetry.so") + "\n"
	case "distro":
		var lock distroLock
		if err := readJSON(c.DistroLock, &lock); err != nil {
			return snapshot{}, err
		}
		v, err = verifyDistro(c.Runtime, c.PHP, lock, c.Worker)
		provider = lock.Provider
	default:
		return snapshot{}, errors.New("invalid runtime kind")
	}
	if err != nil {
		return snapshot{}, err
	}
	if inside(runtime, dest) {
		return snapshot{}, errors.New("private configuration must be outside verified runtime")
	}
	var group any
	s := snapshot{copies: map[string][]byte{}, tree: map[string]string{".": "directory"}, gid: -1, dirMode: 0700, fileMode: 0600}
	if (c.Worker == "") != (c.ReadGroup == "") {
		return snapshot{}, errors.New("provide --worker and --read-group together")
	}
	if c.Worker != "" {
		if !accountName.MatchString(c.ReadGroup) {
			return snapshot{}, errors.New("invalid worker group")
		}
		g, err := user.LookupGroup(c.ReadGroup)
		if err != nil {
			return snapshot{}, err
		}
		n, err := strconv.Atoi(g.Gid)
		if err != nil {
			return snapshot{}, err
		}
		cred, err := account(c.Worker)
		if err != nil {
			return snapshot{}, err
		}
		if n <= 0 || !slices.Contains(cred.Groups, uint32(n)) {
			return snapshot{}, errors.New("select a non-root group containing the FPM worker")
		}
		group = c.ReadGroup
		s.gid = n
		s.dirMode = 0750
		s.fileMode = 0640
	}
	selections := object{}
	sources := object{}
	for _, spec := range c.Sources {
		one, err := spec.collect(root, loader)
		if err != nil {
			return snapshot{}, err
		}
		selections[spec.name] = one.selection
		sources[spec.name] = one.sources
		s.tree[spec.name] = "directory"
		s.tree[spec.name+"/conf.d"] = "directory"
		for name, data := range one.contents {
			key := spec.name + "/" + name
			s.copies[key] = data
			s.tree[key] = fmt.Sprintf("%x", sha256.Sum256(data))
		}
	}
	s.receipt = object{"provider": provider, "runtime_sha256": v["tree_sha256"], "activated": false, "source_effective_verified": false, "destination": dest, "runtime": runtime, "config_root": root, "source_selection": selections, "worker_access_verified": c.Worker != "", "worker_uid": v["worker_uid"], "read_group": group, "sources": sources}
	return s, nil
}
func (c sapiConfig) sapi(path string, verify bool) (object, error) {
	var dest string
	var err error
	if verify {
		if !realDir(path) {
			return nil, errors.New("invalid private PHP configuration directory")
		}
		dest, err = absolute(path)
	} else {
		dest, err = destination(path)
	}
	if err != nil {
		return nil, err
	}
	s, err := c.snapshot(dest)
	if err != nil {
		return nil, err
	}
	if verify {
		file := filepath.Join(dest, "receipt.json")
		if !modeOK(file, false, 0600, -1) {
			return nil, errors.New("private PHP configuration receipt ownership or permissions changed")
		}
		var receipt object
		if err := readJSON(file, &receipt); err != nil {
			return nil, err
		}
		if !same(receipt, s.receipt) {
			return nil, errors.New("private PHP configuration identity or sources changed")
		}
		tree := map[string]string{}
		err = filepath.WalkDir(dest, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == file {
				return nil
			}
			rel, _ := filepath.Rel(dest, path)
			if len(tree) > 600 {
				return errors.New("too many configuration entries")
			}
			mode := s.fileMode
			if d.IsDir() {
				mode = s.dirMode
			}
			if !modeOK(path, d.IsDir(), uint32(mode), s.gid) {
				return errors.New("private PHP configuration ownership or permissions changed")
			}
			if d.IsDir() {
				tree[rel] = "directory"
				return nil
			}
			_, data, err := readConfig(path, dest)
			if err != nil {
				return err
			}
			tree[rel] = fmt.Sprintf("%x", sha256.Sum256(data))
			return nil
		})
		if err != nil {
			return nil, err
		}
		if !same(s.tree, tree) {
			return nil, errors.New("private PHP configuration changed since staging")
		}
		if c.Worker != "" {
			if _, err := workerAccess(dest, c.Worker); err != nil {
				return nil, err
			}
		}
		return object{"verified": true, "scope": "configuration_snapshot_only", "activated": false, "source_effective_verified": false, "worker_access_verified": c.Worker != "", "destination": path}, nil
	}
	err = stageDir(dest, 0700, func(stage string) error {
		for _, spec := range c.Sources {
			if err := os.MkdirAll(filepath.Join(stage, spec.name, "conf.d"), 0700); err != nil {
				return err
			}
		}
		for name, data := range s.copies {
			if err := writeFile(filepath.Join(stage, name), data, 0600); err != nil {
				return err
			}
		}
		if s.gid >= 0 {
			parent := filepath.Dir(stage)
			if err := os.Chown(parent, -1, s.gid); err != nil {
				return err
			}
			if err := os.Chmod(parent, s.dirMode); err != nil {
				return err
			}
			if err := filepath.WalkDir(stage, func(path string, d os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if err = os.Chown(path, -1, s.gid); err != nil {
					return err
				}
				if d.IsDir() {
					return os.Chmod(path, s.dirMode)
				}
				return os.Chmod(path, s.fileMode)
			}); err != nil {
				return err
			}
			if _, err := workerAccess(stage, c.Worker); err != nil {
				return err
			}
		}
		return writeJSON(filepath.Join(stage, "receipt.json"), s.receipt)
	})
	return s.receipt, err
}

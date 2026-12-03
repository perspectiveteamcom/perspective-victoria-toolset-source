package journal

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type FileState struct {
	SHA        string            `json:"sha256"`
	Mode       uint32            `json:"mode"`
	UID        int               `json:"uid"`
	GID        int               `json:"gid"`
	Attributes map[string]string `json:"xattrs"`
}

func attributes(fd int) (map[string][]byte, error) {
	n, err := unix.Flistxattr(fd, nil)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, n)
	if n > 0 {
		n, err = unix.Flistxattr(fd, buf)
		if err != nil {
			return nil, err
		}
	}
	values := map[string][]byte{}
	for _, key := range strings.Split(string(buf[:n]), "\x00") {
		if key == "" {
			continue
		}
		size, err := unix.Fgetxattr(fd, key, nil)
		if err != nil {
			return nil, err
		}
		data := make([]byte, size)
		if size > 0 {
			size, err = unix.Fgetxattr(fd, key, data)
			if err != nil {
				return nil, err
			}
		}
		values[key] = data[:size]
	}
	return values, nil
}
func StateOf(path string) (*FileState, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("managed path is not a regular file: %s", path)
	}
	st := info.Sys().(*syscall.Stat_t)
	attrs, err := attributes(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	r := FileState{Mode: st.Mode & 07777, UID: int(st.Uid), GID: int(st.Gid), Attributes: map[string]string{}}
	for k, v := range attrs {
		r.Attributes[k] = fmt.Sprintf("%x", sha256.Sum256(v))
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return nil, err
	}
	r.SHA = fmt.Sprintf("%x", h.Sum(nil))
	return &r, nil
}
func Publish(source, dest string, expected *FileState, preserve bool, check func(*FileState) error) error {
	f, err := os.CreateTemp(filepath.Dir(dest), ".observability-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	in, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	if _, err = io.Copy(f, in); err != nil {
		return err
	}
	if err = f.Chown(expected.UID, expected.GID); err != nil {
		return err
	}
	if err = unix.Fchmod(int(f.Fd()), expected.Mode); err != nil {
		return err
	}
	if preserve {
		a, err := attributes(int(in.Fd()))
		if err != nil {
			return err
		}
		b, err := attributes(int(f.Fd()))
		if err != nil {
			return err
		}
		for k := range b {
			if _, ok := a[k]; !ok {
				if err = unix.Fremovexattr(int(f.Fd()), k); err != nil {
					return err
				}
			}
		}
		for k, v := range a {
			if err = unix.Fsetxattr(int(f.Fd()), k, v, 0); err != nil {
				return err
			}
		}
		info, err := in.Stat()
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		if err = unix.UtimesNano(f.Name(), []unix.Timespec{{Sec: st.Atim.Sec, Nsec: st.Atim.Nsec}, {Sec: st.Mtim.Sec, Nsec: st.Mtim.Nsec}}); err != nil {
			return err
		}
	}
	if err = f.Sync(); err != nil {
		return err
	}
	actual, err := StateOf(f.Name())
	if err != nil {
		return err
	}
	if actual.SHA != expected.SHA || actual.Mode != expected.Mode || actual.UID != expected.UID || actual.GID != expected.GID || preserve && !reflect.DeepEqual(actual.Attributes, expected.Attributes) {
		return errors.New("atomic file state differs from receipt: " + dest)
	}
	if err = check(actual); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), dest); err != nil {
		return err
	}
	return syncPath(filepath.Dir(dest))
}

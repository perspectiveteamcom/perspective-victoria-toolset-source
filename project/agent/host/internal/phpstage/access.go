package phpstage

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"
	"time"
)

var accountName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_-]{0,47}$")

func account(name string) (*syscall.Credential, error) {
	if !accountName.MatchString(name) {
		return nil, errors.New("invalid FPM worker name")
	}
	u, err := user.Lookup(name)
	if err != nil {
		return nil, err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil || uid == 0 {
		return nil, errors.New("FPM worker must not be root")
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	cred := &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	ids, err := u.GroupIds()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		n, err := strconv.ParseUint(id, 10, 32)
		if err != nil {
			return nil, err
		}
		cred.Groups = append(cred.Groups, uint32(n))
	}
	return cred, nil
}
func CheckAccess(root string) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == filepath.Join(root, "receipt.json") {
			return nil
		}
		mode := uint32(4)
		if d.IsDir() {
			mode = 5
		}
		return syscall.Access(path, mode)
	})
}
func workerAccess(root, name string) (uint32, error) {
	cred, err := account(name)
	if err != nil {
		return 0, err
	}
	if os.Geteuid() == int(cred.Uid) {
		return cred.Uid, CheckAccess(root)
	}
	if os.Geteuid() != 0 {
		return 0, errors.New("run worker verification as root or as the selected worker")
	}
	// The invoking user's private build directory need not be traversable by FPM.
	exe, err := os.Open("/proc/self/exe")
	if err != nil {
		return 0, err
	}
	defer exe.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3", "verify-worker-access", root)
	cmd.ExtraFiles = []*os.File{exe}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	if err = cmd.Run(); err != nil {
		return 0, errors.New("the FPM worker cannot read the staged runtime or traverse its parent directories")
	}
	return cred.Uid, nil
}

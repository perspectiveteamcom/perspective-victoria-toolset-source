package native

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func installFile(src, dest string, mode os.FileMode) error {
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("expected a regular file: %s", src)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dest), ".observability-install-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(mode)
	}
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	return os.Rename(out.Name(), dest)
}
func VerifiedBinaries(dir string, out io.Writer) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if os.IsNotExist(err) {
		if _, absent := os.Stat(dir); os.IsNotExist(absent) {
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	verified := []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		checksum, name, ok := strings.Cut(line, "  ")
		if !ok || !filepath.IsLocal(name) || filepath.Base(name) != name || slices.Contains(verified, name) {
			return nil, errors.New("invalid binary checksum manifest")
		}
		checksumBytes, err := hex.DecodeString(checksum)
		if err != nil || len(checksumBytes) != sha256.Size {
			return nil, errors.New("invalid checksum")
		}
		path := filepath.Join(dir, name)
		st, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid binary: %s", name)
		}
		in, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		_, err = io.Copy(h, in)
		if err = errors.Join(err, in.Close()); err != nil {
			return nil, err
		}
		if !slices.Equal(h.Sum(nil), checksumBytes) {
			return nil, fmt.Errorf("checksum mismatch for %s", name)
		}
		verified = append(verified, name)
		fmt.Fprintln(out, name+": OK")
	}
	return verified, nil
}
func installBinaries(dir, dest string, out io.Writer) error {
	verified, err := VerifiedBinaries(dir, out)
	if err != nil {
		return err
	}
	for _, name := range verified {
		if err := installFile(filepath.Join(dir, name), filepath.Join(dest, name), 0755); err != nil {
			return err
		}
	}
	return nil
}

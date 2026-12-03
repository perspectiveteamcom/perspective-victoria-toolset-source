// Package releasebin distributes the executables built for a release.
package releasebin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

var Architectures = []string{"amd64", "arm64"}

func Path(name, arch string) string { return filepath.Join(name, "linux-"+arch, name) }

func expected(root, name, arch string) (string, error) {
	if arch != "amd64" && arch != "arm64" {
		return "", fmt.Errorf("unsupported Linux architecture %q", arch)
	}
	var manifest map[string]string
	path := filepath.Join(root, "libexec", "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("install the complete binary release: %w", err)
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("invalid binary release manifest: %w", err)
	}
	sum := manifest[Path(name, arch)]
	if raw, e := hex.DecodeString(sum); e != nil || len(raw) != sha256.Size {
		return "", fmt.Errorf("missing or invalid checksum for %s (%s)", name, arch)
	}
	return sum, nil
}

func openExecutable(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil, fmt.Errorf("expected an executable: %s", path)
	}
	return os.Open(path)
}

func copyChecked(in *os.File, out io.Writer, sum string) error {
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, hash), in); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != sum {
		return fmt.Errorf("executable checksum mismatch: %s", in.Name())
	}
	return nil
}

// Copy publishes the executable only after verifying its bytes against the release manifest.
func Copy(root, name, dest, arch string) error {
	sum, err := expected(root, name, arch)
	if err != nil {
		return err
	}
	in, err := openExecutable(filepath.Join(root, "libexec", Path(name, arch)))
	if err != nil {
		return err
	}
	defer in.Close()
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".binary-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = copyChecked(in, tmp, sum)
	if err == nil {
		err = tmp.Chmod(0755)
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

func Verify(root, path, name, arch string) error {
	sum, err := expected(root, name, arch)
	if err != nil {
		return err
	}
	in, err := openExecutable(path)
	if err != nil {
		return err
	}
	defer in.Close()
	return copyChecked(in, io.Discard, sum)
}

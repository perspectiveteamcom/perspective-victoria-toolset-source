package deployment

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"victoria/internal/releasebin"
)

func (s Settings) targetArchitecture() (string, error) {
	arch := s.Architecture
	if s.Binaries != "" {
		data, err := os.ReadFile(filepath.Join(s.Binaries, "manifest.json"))
		if err != nil {
			return "", err
		}
		var rows []struct{ Architecture string }
		if err = json.Unmarshal(data, &rows); err != nil {
			return "", err
		}
		for _, r := range rows {
			if r.Architecture == "" {
				continue
			}
			if arch != "" && arch != r.Architecture {
				return "", errors.New("target architecture conflicts with native package")
			}
			arch = r.Architecture
		}
	}
	if arch == "" {
		arch = runtime.GOARCH
	}
	if arch != "amd64" && arch != "arm64" {
		return "", errors.New("select a Linux native architecture: amd64 or arm64")
	}
	return arch, nil
}
func (b bundle) copyNative(source, target string) error {
	return releasebin.Copy(b.root, source, filepath.Join(b.stage, "agent", target), b.Architecture)
}

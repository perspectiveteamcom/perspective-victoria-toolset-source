package manager

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"victoria/internal/configfile"
	"victoria/internal/releasebin"
)

func verifyBundle(root, dir string, metadata configfile.Object) error {
	native := metadata["runtime"] == "native" || metadata["runtime"] == "hypernode"
	arch, _ := metadata["architecture"].(string)
	verify := func(rel, name, architecture string) error {
		return releasebin.Verify(root, filepath.Join(dir, rel), name, architecture)
	}
	if native {
		for _, name := range []string{"observability-agent", "run-with-telemetry"} {
			if err := verify(name, name, arch); err != nil {
				return err
			}
		}
	}
	features, _ := metadata["features"].([]any)
	for _, feature := range features {
		var name string
		switch feature {
		case "rum":
			name = "rum-gateway"
		case "profiles":
			name = "profile-gateway"
		case "releases":
			name = "release-marker"
		default:
			continue
		}
		if native && name != "release-marker" {
			if err := verify(filepath.Join("gateways", name), name, arch); err != nil {
				return err
			}
			continue
		}
		for _, target := range releasebin.Architectures {
			if err := verify(releasebin.Path(name, target), name, target); err != nil {
				return err
			}
		}
		recipe := filepath.Join(name, "Dockerfile")
		original, err := os.ReadFile(filepath.Join(root, "libexec", recipe))
		if err != nil {
			return err
		}
		packaged, err := os.ReadFile(filepath.Join(dir, recipe))
		if err != nil {
			return err
		}
		if !bytes.Equal(original, packaged) {
			return fmt.Errorf("container recipe changed: %s", name)
		}
	}
	return nil
}

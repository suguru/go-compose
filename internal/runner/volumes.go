package runner

import (
	"fmt"
	"os"
	"path/filepath"

	linux "github.com/goccy/go-linux"
	"github.com/suguru/go-compose/internal/compose"
)

func openVolume(v compose.Volume) (*linux.HostDir, error) {
	if v.Named {
		// Do not follow project-provided symlinks into unrelated host directories.
		root := filepath.Dir(filepath.Dir(v.HostPath))
		for _, p := range []string{root, filepath.Dir(v.HostPath), v.HostPath} {
			if err := os.Mkdir(p, 0700); err != nil && !os.IsExist(err) {
				return nil, err
			}
			info, err := os.Lstat(p)
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("%s: expected a directory, not a file or symlink", p)
			}
		}
	} else if !v.ReadOnly {
		if err := os.MkdirAll(v.HostPath, 0755); err != nil {
			return nil, err
		}
	}
	return linux.OpenHostDir(v.HostPath)
}

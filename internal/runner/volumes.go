package runner

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	linux "github.com/goccy/go-linux"
	"github.com/suguru/go-compose/internal/compose"
)

type volumeMount struct {
	linux.Mount
	io.Closer
	isFile bool
}

func openVolume(v compose.Volume) (*volumeMount, error) {
	if !v.Named && !v.Anonymous {
		info, err := os.Stat(v.HostPath)
		switch {
		case os.IsNotExist(err):
			// A missing writable source keeps the directory bind default.
		case err != nil:
			return nil, err
		case info.Mode().IsRegular():
			return openFileMount(v, info)
		case !info.IsDir():
			return nil, fmt.Errorf("%s: expected a regular file or directory", v.HostPath)
		}
	}
	dir, err := openDirectory(v)
	if err != nil {
		return nil, err
	}
	return &volumeMount{Mount: linux.Mount{Path: v.Target, FS: dir, ReadOnly: v.ReadOnly}, Closer: dir}, nil
}

func openDirectory(v compose.Volume) (*linux.HostDir, error) {
	if v.Named {
		// Do not follow project-provided symlinks into unrelated host directories.
		root := filepath.Dir(filepath.Dir(v.HostPath))
		for _, p := range []string{root, filepath.Dir(v.HostPath), v.HostPath} {
			if !v.RequireExisting {
				if err := os.Mkdir(p, 0700); err != nil && !os.IsExist(err) {
					return nil, err
				}
			}
			info, err := os.Lstat(p)
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("%s: expected a directory, not a file or symlink", p)
			}
		}
	} else if !v.RequireExisting && !v.ReadOnly {
		if err := os.MkdirAll(v.HostPath, 0755); err != nil {
			return nil, err
		}
	}
	return linux.OpenHostDir(v.HostPath)
}

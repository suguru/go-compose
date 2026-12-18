package runner

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type recordListings struct {
	fs.FS
	listed []string
}

func (r *recordListings) ReadDir(dir string) ([]fs.DirEntry, error) {
	r.listed = append(r.listed, dir)
	return fs.ReadDir(r.FS, dir)
}

func (r *recordListings) Lstat(name string) (fs.FileInfo, error) {
	return fs.Lstat(r.FS, name)
}

func (r *recordListings) ReadLink(name string) (string, error) {
	return fs.ReadLink(r.FS, name)
}

func TestBuildInputTraversal(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"docker/config/app.yml", "docker/config/extra.yml", "docker/config/other", "docker/unrelated", "vendor/unused", "file name", "src/code"} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("vendor", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		step          string
		listed, files []string
	}{
		{"COPY --chown=1000 ./docker/config/app.yml /etc/app/", nil, []string{"docker/config/app.yml"}},
		{`COPY ["file name", "src/code", "/app/"]`, nil, []string{"file name", "src/code"}},
		{"ADD docker/config/*.yml /etc/app/", []string{"docker/config"}, []string{"docker/config/app.yml", "docker/config/extra.yml"}},
		{"COPY src/code src /app/", []string{"src"}, []string{"src/code"}},
		{"COPY docker/c* docker/config/app.yml /app/", []string{"docker", "docker/config"}, []string{"docker/config/app.yml", "docker/config/extra.yml", "docker/config/other"}},
		{"COPY link/unused /app/", nil, []string{"link"}},
	} {
		t.Run(tc.step, func(t *testing.T) {
			recipe := []byte("FROM scratch\n" + tc.step + "\n")
			source := &recordListings{FS: os.DirFS(dir)}
			var files []string
			err := fs.WalkDir(inputFS{source, dockerfileInputs(recipe)}, ".", func(name string, e fs.DirEntry, err error) error {
				if err == nil && !e.IsDir() {
					files = append(files, name)
				}
				return err
			})
			if err != nil || !slices.Equal(files, tc.files) || !slices.Equal(source.listed, tc.listed) {
				t.Fatalf("files %v, listed %v: %v", files, source.listed, err)
			}
		})
	}
}

package runner

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/suguru/go-compose/internal/compose"
)

func TestFileMountOnlySharesOpenedFile(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "config")
	other := filepath.Join(dir, "private")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := openVolume(compose.Volume{HostPath: source, Target: "/etc/config"})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if !m.isFile {
		t.Fatal("expected a file bind")
	}
	entries, err := fs.ReadDir(m.FS, ".")
	if err != nil || len(entries) != 1 || entries[0].Name() != "file" {
		t.Fatal(entries, err)
	}
	moved := source + ".old"
	if err := os.Rename(source, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, source); err != nil {
		t.Fatal(err)
	}
	share := m.FS.(fileShare)
	for _, name := range []string{"private", "../private", "file/../private", other} {
		if _, err := share.Open(name); err == nil {
			t.Fatalf("opened %s", name)
		}
		if err := share.WriteFile(name, []byte("bad"), 0600); err == nil {
			t.Fatalf("wrote %s", name)
		}
	}
	if data, err := fs.ReadFile(share, "file"); err != nil || string(data) != "original" {
		t.Fatal(string(data), err)
	}
	if err := share.WriteFile("file", []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{moved: "new", other: "secret"} {
		if data, err := os.ReadFile(name); err != nil || string(data) != want {
			t.Fatal(name, string(data), err)
		}
	}
}

func TestReadOnlyFileMount(t *testing.T) {
	source := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := openVolume(compose.Volume{HostPath: source, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if !m.ReadOnly || m.FS.(fileShare).WriteFile("file", []byte("bad"), 0600) == nil {
		t.Fatal("expected read-only file")
	}
}

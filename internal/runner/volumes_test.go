package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/suguru/go-compose/internal/compose"
)

func TestNamedVolumeRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, ".go-compose")); err != nil {
		t.Fatal(err)
	}
	_, err := openVolume(compose.Volume{Named: true, HostPath: filepath.Join(root, ".go-compose", "volumes", "data")})
	if err == nil {
		t.Fatal("followed symlink")
	}
}

func TestVolumeSmoke(t *testing.T) {
	if os.Getenv("GO_COMPOSE_SMOKE") != "1" {
		t.Skip("set GO_COMPOSE_SMOKE=1 for BusyBox mounts")
	}
	dir := t.TempDir()
	const fixture = "../../testdata/volumes"
	if err := os.CopyFS(filepath.Join(dir, "input"), os.DirFS(fixture+"/input")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(fixture + "/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err := compose.ParseAt(data, dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	for i := 1; i <= 2; i++ {
		if err := PullMissing.Run(ctx, plan, silent{}); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "output", "messages.txt"))
		if err != nil || string(got) != strings.Repeat("hello from the host\n", i) {
			t.Fatalf("run %d: output %q: %v", i, got, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "input", "unexpected")); !os.IsNotExist(err) {
			t.Fatal("read-only input was modified", err)
		}
	}
}

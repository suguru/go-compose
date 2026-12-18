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

func TestAnonymousVolumeCleanupOnPreparationError(t *testing.T) {
	tmp, dir := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", tmp)
	plan, _, err := compose.ParseAt([]byte(`services:
  app:
    image: demo
    volumes: [/cache, existing:/data]
volumes:
  existing: {external: true}
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	err = PullNever.Run(t.Context(), plan, silent{})
	if err == nil || !strings.Contains(err.Error(), "services.app.volumes[1]") {
		t.Fatalf("expected missing external volume: %v", err)
	}
	for _, root := range []string{tmp, dir} {
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Fatal(entries, err)
		}
	}
}

func TestAnonymousVolumeSmoke(t *testing.T) {
	if os.Getenv("GO_COMPOSE_SMOKE") != "1" {
		t.Skip("set GO_COMPOSE_SMOKE=1 for BusyBox mounts")
	}
	dir, tmp := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", tmp)
	plan, _, err := compose.ParseAt([]byte(`services:
  app:
    image: busybox:1.37
    restart: on-failure:1
    volumes:
      - /cache
      - type: volume
        target: /other
      - data:/data
    command:
      - sh
      - -ec
      - |
        test ! -e /other/marker
        if ! test -e /cache/marker; then
          touch /cache/marker
          echo start >> /data/log
          exit 1
        fi
        echo restarted >> /data/log
volumes:
  data: {driver: local, name: saved}
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	for i := 1; i <= 2; i++ {
		if err := PullMissing.Run(ctx, plan, silent{}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, ".go-compose/volumes/saved/log"))
		if err != nil || string(data) != strings.Repeat("start\nrestarted\n", i) {
			t.Fatalf("run %d: %q %v", i, data, err)
		}
		if files, err := filepath.Glob(filepath.Join(tmp, "go-compose-volume-*")); err != nil || len(files) > 0 {
			t.Fatal(files, err)
		}
	}
}

func TestFileVolumeSmoke(t *testing.T) {
	if os.Getenv("GO_COMPOSE_SMOKE") != "1" {
		t.Skip("set GO_COMPOSE_SMOKE=1 for BusyBox mounts")
	}
	dir := t.TempDir()
	for name, data := range map[string]string{"settings": "hello", "out": "old contents", "private": "secret"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	plan, _, err := compose.ParseAt([]byte(`services:
  files:
    image: busybox:1.37
    # Mount setup must work without image utilities on PATH.
    environment:
      PATH: /nonexistent
    volumes:
      - ./settings:/etc/custom settings:ro
      - type: bind
        source: ./out
        target: /new dir/result
    command:
      - /bin/sh
      - -ec
      - |
        export PATH=/bin:/usr/bin
        for tool in /.go-compose-tools-*; do test ! -e "$$tool"; done
        test -f /etc/passwd
        test "$$(cat '/etc/custom settings')" = hello
        if (echo fail > '/etc/custom settings') 2>/dev/null; then exit 1; fi
        test ! -e /etc/private
        test "$$(cat '/new dir/result')" = 'old contents'
        cat '/etc/custom settings' > '/new dir/result'
        echo ' world' >> '/new dir/result'
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	if err := PullMissing.Run(ctx, plan, silent{}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"settings": "hello", "out": "hello world\n", "private": "secret"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
}

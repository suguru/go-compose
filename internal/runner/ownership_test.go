package runner

import (
	"os"
	"path/filepath"
	"testing"

	linux "github.com/goccy/go-linux"
	"github.com/suguru/go-compose/internal/compose"
)

func TestVolumeAccount(t *testing.T) {
	const owner = "writer:x:4321:123::/:/bin/sh\n"
	for _, tc := range []struct{ name, passwd, want string }{
		{"owner", owner, "writer"},
		{"missing", "", ""},
		{"ambiguous", owner + "other:x:4321:123::/:/bin/sh\n", ""},
		{"occupied", owner + "other:x:1000:123::/:/bin/sh\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := volumeAccount(tc.passwd, 4321); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWritableDirectories(t *testing.T) {
	mounts := []linux.Mount{{FS: &linux.HostDir{}}, {FS: &linux.HostDir{}}, {Path: "/.go-compose-test", FS: fileShare{}}}
	volumes := []compose.Volume{{Target: "/data"}, {Target: "/config", ReadOnly: true}, {Target: "/settings"}}
	if dirs := writableDirectories(volumes, mounts); len(dirs) != 1 || dirs[0] != "data" {
		t.Fatal(dirs)
	}
	volumes[2].Target = "/etc/passwd"
	if dirs := writableDirectories(volumes, mounts); len(dirs) != 0 {
		t.Fatal("must preserve mounted account database")
	}
}

// Build an unrelated image offline. Its entrypoint switches accounts by
// name, as Redis does. The private directory must stay private on the host.
func TestImageDirectoryOwner(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	busybox, err := mountTools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "busybox"), busybox, 0755); err != nil {
		t.Fatal(err)
	}
	const recipe = `FROM scratch
COPY busybox /bin/busybox
RUN ["/bin/busybox","ln","-sf","busybox","/bin/sh"]
RUN /bin/busybox mkdir -p /etc /store && \
    echo 'root:x:0:0::/:/bin/sh' > /etc/passwd && \
    echo 'writer:x:4321:4321::/:/bin/sh' >> /etc/passwd && \
    /bin/busybox chown 4321:4321 /store
CMD ["/bin/busybox","su","writer","-c","/bin/busybox id -u > /store/owner"]
`
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(recipe), 0644); err != nil {
		t.Fatal(err)
	}
	plan, _, err := compose.ParseAt([]byte(`services:
  worker:
    build: .
    volumes: [data:/store]
volumes:
  data: {}
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := PullNever.Run(t.Context(), plan, silent{}); err != nil {
		t.Fatal(err)
	}
	store := plan[0].Volumes[0].HostPath
	if data, err := os.ReadFile(filepath.Join(store, "owner")); err != nil || string(data) != "1000\n" {
		t.Fatalf("owner %q: %v", data, err)
	}
	if info, err := os.Stat(store); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("volume %v: %v", info, err)
	}
}

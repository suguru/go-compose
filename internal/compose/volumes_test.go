package compose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveVolumes(t *testing.T) {
	dir := t.TempDir()
	plan, _, err := ParseAt([]byte(`services:
  a:
    image: busybox
    volumes: ["./out:/out:rw", "shared:/data"]
  b:
    image: busybox
    volumes:
      - type: volume
        source: shared
        target: /in
        read_only: true
volumes:
  shared:
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	out, writer, reader := plan[0].Volumes[0], plan[0].Volumes[1], plan[1].Volumes[0]
	if out.Named || out.ReadOnly || out.HostPath != filepath.Join(dir, "out") {
		t.Fatal(out)
	}
	if !writer.Named || writer.ReadOnly || !reader.ReadOnly || reader.HostPath != writer.HostPath || writer.HostPath != filepath.Join(dir, ".go-compose", "volumes", "shared") {
		t.Fatal(writer, reader)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatal("config changed project directory", entries, err)
	}
}

func TestInvalidVolumes(t *testing.T) {
	for volumes, want := range map[string]string{
		"['/data']":                        "SOURCE",
		"['./dir:/data:z']":                "ro or rw",
		"['cache:/data']":                  "undeclared",
		"['./dir:relative']":               "target",
		"['./dir:/']":                      "target",
		"['./dir:/data','./other:/data/']": "duplicate",
		"[{type: tmpfs, target: /tmp}]":    ".type",
		"[{type: volume, source: ../escape, target: /data}]":                ".source",
		"[{type: bind, source: ./data, target: /data, read_only: 'false'}]": ".read_only",
	} {
		_, _, err := Parse([]byte("services: {web: {image: busybox, volumes: " + volumes + "}}"))
		if err == nil || !strings.Contains(err.Error(), "services.web.volumes") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", volumes, err, want)
		}
	}
}

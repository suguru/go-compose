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
		"['relative']":                                       "target",
		"[':/missing']":                                      ".source",
		"[{type: bind, target: /data}]":                      ".source",
		"['/data', './other:/data']":                         "duplicate",
		"['./dir:/data:z']":                                  "ro or rw",
		"['cache:/data']":                                    "undeclared",
		"['./dir:relative']":                                 "target",
		"['./dir:/']":                                        "target",
		"['./dir:/data','./other:/data/']":                   "duplicate",
		"[{type: tmpfs, target: /tmp}]":                      ".type",
		"[{type: volume, source: ../escape, target: /data}]": ".source",
		"[{type: bind, source: ./data, target: /data, read_only: 'false'}]": ".read_only",
	} {
		_, _, err := Parse([]byte("services: {web: {image: busybox, volumes: " + volumes + "}}"))
		if err == nil || !strings.Contains(err.Error(), "services.web.volumes") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", volumes, err, want)
		}
	}
}

func TestVolumeOptionsAndAnonymousMounts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("STORE", "search-data")
	plan, _, err := ParseAt([]byte(`name: example
services:
  search:
    image: demo
    volumes:
      - data:/index
      - existing:/old
      - input:/input
      - /cache
      - type: volume
        target: /scratch
        read_only: true
volumes:
  data:
    name: ${STORE}
    labels: [role=index, local]
    driver: local
  existing:
    external: true
  input:
    driver: local
    driver_opts: {type: none, device: ./src, o: "bind,ro"}
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	mounts := plan[0].Volumes
	if mounts[0].Labels["role"] != "index" || !mounts[0].Named || mounts[0].HostPath != filepath.Join(dir, ".go-compose/volumes/search-data") {
		t.Fatal(mounts[0])
	}
	if !mounts[1].RequireExisting || mounts[1].HostPath != filepath.Join(dir, ".go-compose/volumes/existing") {
		t.Fatal(mounts[1])
	}
	if mounts[2].Named || !mounts[2].ReadOnly || !mounts[2].RequireExisting || mounts[2].HostPath != filepath.Join(dir, "src") {
		t.Fatal(mounts[2])
	}
	for _, v := range mounts[3:] {
		if !v.Anonymous || v.Named || v.HostPath != "" || v.Source != "" {
			t.Fatal(v)
		}
	}
	if mounts[3].Target != "/cache" || !mounts[4].ReadOnly {
		t.Fatal(mounts)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
}

func TestInvalidVolumeDeclarations(t *testing.T) {
	for opts, field := range map[string]string{
		"name: ../escape":                    "name",
		"driver: nfs":                        "driver",
		"external: 'true'":                   "external",
		"external: true, driver: local":      "external",
		"driver_opts: {type: nfs}":           "driver_opts.type",
		"driver_opts: {device: ./data}":      "driver_opts",
		"driver_opts: {o: bind, device: ''}": "driver_opts.device",
		"driver_opts: {o: remount}":          "driver_opts.o",
		"other: true":                        "other",
	} {
		_, _, err := Parse([]byte("services: {app: {image: demo}}\nvolumes: {data: {" + opts + "}}"))
		if err == nil || !strings.Contains(err.Error(), "volumes.data."+field) {
			t.Errorf("%s: %v", opts, err)
		}
	}
}

func TestVolumeOptionsWithOverrides(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_VOLUME", "shared")
	base := []byte(`services: {app: {image: demo, volumes: [/cache, data:/data]}}
volumes: {data: {driver: local}}`)
	override := []byte(`services: {app: {volumes: [/cache]}}
volumes: {data: {name: "${DATA_VOLUME}", labels: {role: storage}}}`)
	plan, _, err := Options{}.ParseFiles([][]byte{base, override}, dir)
	if err != nil {
		t.Fatal(err)
	}
	mounts := plan[0].Volumes
	if len(mounts) != 2 || !mounts[0].Anonymous || mounts[1].HostPath != filepath.Join(dir, ".go-compose/volumes/shared") || mounts[1].Labels["role"] != "storage" {
		t.Fatal(mounts)
	}
}

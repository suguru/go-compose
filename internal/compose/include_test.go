package compose

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestNestedInclude(t *testing.T) {
	t.Setenv("COMPOSE_PROJECT_NAME", "")
	t.Setenv("COMPOSE_PROFILES", "")
	dir := writeProject(t, map[string]string{
		".env":     "PART=api\nGC_TAG=parent\n",
		"api/.env": "GC_TAG=child\nGC_LOCAL=local\n",
		"api/compose.yaml": `include: [db/compose.yaml]
services:
  api:
    build: ./app
    depends_on: [db]
    env_file: runtime.env
    volumes: ["./input:/input:ro", "data:/data"]
  skipped:
    profiles: [extra]
    image: test
    env_file: missing.env
`,
		"api/runtime.env": "RESULT=${GC_TAG}-${GC_LOCAL}\n",
		"api/db/compose.yaml": `version: "3"
services:
  db:
    image: "db:${GC_TAG}"
    volumes: ["data:/db"]
volumes:
  data:
`,
	})
	plan, warnings, err := ParseAt([]byte(`name: root
include:
  - ${PART}/compose.yaml
services:
  client:
    image: "client:${GC_LOCAL:-isolated}"
    depends_on: [api]
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 3 || len(warnings) != 1 {
		t.Fatal(plan, warnings)
	}
	db, api, client := plan[0], plan[1], plan[2]
	if db.Image != "db:parent" || api.Name != "api" || client.Image != "client:isolated" || api.Project != "root" {
		t.Fatal(plan)
	}
	if api.Build.Context != filepath.Join(dir, "api/app") || !slices.Equal(api.Env, []string{"RESULT=parent-local"}) {
		t.Fatal(api)
	}
	if api.Volumes[0].HostPath != filepath.Join(dir, "api/input") || api.Volumes[1].HostPath != db.Volumes[0].HostPath || db.Volumes[0].HostPath != filepath.Join(dir, ".go-compose/volumes-root/data") {
		t.Fatal(api.Volumes, db.Volumes)
	}
}

func TestIncludeOverridesAndProjectDirectory(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"base/compose.yaml": `services:
  api:
    image: "app:${GC_VERSION}"
    command: [old]
    env_file: service.env
    depends_on: [db]
`,
		"override.yaml":    `services: {api: {command: ["echo", "$$HOME"]}}`,
		"defaults.env":     "GC_VERSION=first\n",
		"dev.env":          "GC_VERSION=second\n",
		"work/.env":        "GC_VERSION=ignored\n",
		"work/service.env": "LOADED=yes\n",
		"db.yaml":          "services: {db: {image: db}}",
	})
	files := [][]byte{[]byte(`include:
  - path: [base/compose.yaml, override.yaml]
    project_directory: work
    env_file: [defaults.env, dev.env]
`), []byte(`include: [db.yaml]`)}
	plan, _, err := Options{}.ParseFiles(files, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || plan[0].Name != "db" || plan[1].Image != "app:second" || !slices.Equal(plan[1].Command, []string{"echo", "$HOME"}) || !slices.Equal(plan[1].Env, []string{"LOADED=yes"}) {
		t.Fatal(plan)
	}
}

func TestIncludeErrors(t *testing.T) {
	dir := writeProject(t, map[string]string{
		"app.yaml": `services: {app: {image: demo, ports: ["8080:80"]}}
volumes: {data: {}}
`,
		"cycle.yaml": "include: [other.yaml]",
		"other.yaml": "include: [./cycle.yaml]",
		"bad.yaml":   "services: {bad: {image: demo, privileged: true}}",
	})
	for input, want := range map[string]string{
		"app.yaml":                       "include: expected a list",
		"[{}]":                           "include[0].path",
		"[{path: []}]":                   "include[0].path",
		"[{path: app.yaml, other: yes}]": "include[0].other",
		"[{path: app.yaml, env_file: absent.env}]":                         "absent.env",
		"[{path: app.yaml, project_directory: false}]":                     "project_directory",
		"[https://example.com/compose.yaml]":                               "local path",
		"[missing.yaml]":                                                   "missing.yaml",
		"[cycle.yaml]":                                                     "include cycle",
		"[bad.yaml]":                                                       "services.bad.privileged",
		"[app.yaml, app.yaml]":                                             "services.app",
		"[app.yaml]\nservices: {app: {image: demo}}":                       "services.app",
		"[app.yaml]\nvolumes: {data: {}}":                                  "volumes.data",
		"[app.yaml]\nservices: {other: {image: demo, ports: ['8080:81']}}": "already assigned",
	} {
		_, _, err := ParseAt([]byte("include: "+input), dir)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", input, err, want)
		}
	}
}

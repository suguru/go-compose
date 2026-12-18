package compose

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProjectOverrides(t *testing.T) {
	t.Setenv("COMPOSE_PROJECT_NAME", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "extra.env"), []byte("FILE=loaded\n"), 0600); err != nil {
		t.Fatal(err)
	}
	base := []byte(`name: base
x-defaults: &defaults
  image: busybox
  user: 1000
  environment: &env
    A: first
    B: "${COMPOSE_PROJECT_NAME}"
services:
  db: *defaults
  api:
    <<: *defaults
    environment:
      <<: *env
      C: own
    command: [old, command]
    depends_on: [db]
    volumes: ["./first:/in", "cache:/cache"]
    env_file: [{path: missing, required: false}]
volumes:
  cache:
`)
	override := []byte(`name: app
services:
  api:
    user: "123:456"
    command: 'echo "two words" $$HOME'
    entrypoint: /bin/sh -c
    depends_on: [cache]
    pull_policy: never
    env_file: {path: extra.env}
    environment: [A=last, D=a=b]
    volumes: ["./second:/in:ro"]
  cache: {image: redis}
`)
	plan, _, err := Options{}.ParseFiles([][]byte{base, override}, dir)
	if err != nil {
		t.Fatal(err)
	}
	s := plan[len(plan)-1]
	if s.Project != "app" || s.Name != "api" || s.Image != "busybox" || s.User != "123:456" || s.PullPolicy != "never" || len(s.Depends) != 2 {
		t.Fatalf("%+v", s)
	}
	if !slices.Equal(s.Command, []string{"echo", "two words", "$HOME"}) || !slices.Equal(s.Entrypoint, []string{"/bin/sh", "-c"}) {
		t.Fatal(s.Command, s.Entrypoint)
	}
	if !slices.Equal(s.Env, []string{"A=last", "B=app", "C=own", "D=a=b", "FILE=loaded"}) {
		t.Fatal(s.Env)
	}
	if len(s.Volumes) != 2 || !s.Volumes[0].ReadOnly || s.Volumes[0].HostPath != filepath.Join(dir, "second") || s.Volumes[1].HostPath != filepath.Join(dir, ".go-compose", "volumes-app", "cache") {
		t.Fatal(s.Volumes)
	}
}

func TestEnvFileLongAndList(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GC_INHERITED", "host")
	if err := os.WriteFile(filepath.Join(dir, "test.env"), []byte("RAW=\"$GC_INHERITED\"\nGC_INHERITED=file\nEMPTY=file\nGC_ABSENT=file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	plan, _, err := ParseAt([]byte(`services:
  app:
    image: demo
    environment: [GC_INHERITED, EMPTY=, GC_ABSENT]
    env_file: [{path: test.env, format: raw}, {path: absent, required: false}]
    entrypoint: []
    command: ''
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s := plan[0]
	if !slices.Equal(s.Env, []string{"EMPTY=", "GC_INHERITED=host", `RAW="$GC_INHERITED"`}) || !slices.Equal(s.UnsetEnv, []string{"GC_ABSENT"}) || s.Command == nil || s.Entrypoint == nil {
		t.Fatalf("%+v", s)
	}
}

func TestInvalidCompatibilityFields(t *testing.T) {
	for input, want := range map[string]string{
		"user: '1:'": "user", "user: -1": "user", "user: '1:2:3'": "user",
		"entrypoint: true": "entrypoint", "command: 'echo | cat'": "command",
		"environment: ['=bad']": "environment", "env_file: {required: false}": "env_file[0].path",
		"env_file: {path: x, required: 'false'}": "env_file[0].required",
		"env_file: {path: x, format: unknown}":   "env_file[0].format",
		"pull_policy: build":                     "pull_policy", "pull_policy: unknown": "pull_policy",
	} {
		_, _, err := Parse([]byte("services: {svc: {image: demo, " + input + "}}"))
		if err == nil || !strings.Contains(err.Error(), "services.svc."+want) {
			t.Errorf("%s: %v", input, err)
		}
	}
	for _, doc := range []string{"name: ../bad\nservices: {a: {image: i}}", "services: {a: &a {<<: *a}}", "services: {a: *missing}"} {
		if _, _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("accepted %s", doc)
		}
	}
}

func TestOverrideDirectives(t *testing.T) {
	base := []byte(`services:
  app:
    image: demo
    command: [old]
    ports: ["8080:80"]
    environment: {OLD: value}
`)
	override := []byte(`services:
  app:
    command: !reset null
    ports: !override ["9090:90"]
    environment: !override {NEW: value}
`)
	plan, _, err := Options{}.ParseFiles([][]byte{base, override}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := plan[0]
	if s.Command != nil || !slices.Equal(s.Ports, []Port{{9090, 90}}) || !slices.Equal(s.Env, []string{"NEW=value"}) {
		t.Fatalf("%+v", s)
	}
}

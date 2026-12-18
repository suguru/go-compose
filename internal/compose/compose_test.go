package compose

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	plan, w, err := Parse([]byte(`version: "3"
services:
  api:
    image: example
    environment: {KEY: "true"}
    working_dir: /opt
    depends_on: [db]
    command: [run]
    ports: ["127.0.0.1:8080:80"]
  db: {image: postgres}
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(w) != 1 || len(plan) != 2 || plan[0].Name != "db" {
		t.Fatal(w, plan)
	}
	s := plan[1]
	if s.Dir != "/opt" || s.Env[0] != "KEY=true" || s.Command[0] != "run" || s.Ports[0] != (Port{8080, 80}) {
		t.Fatal(s)
	}
}

func TestRejectUnsupported(t *testing.T) {
	for input, want := range map[string]string{
		"a: {build: {secrets: []}}":                                      "services.a.build.secrets",
		"a: {image: i, image: j}":                                        "duplicate",
		"a: {image: i, environment: {KEY: true}}":                        "environment.KEY",
		"a: {image: i, command: true}":                                   "command",
		"a: {image: i, ports: ['0.0.0.0:80:80']}":                        "ports",
		"a: {image: i, ports: ['80:80','80:81']}":                        "already assigned",
		"a: {image: i, depends_on: [b]}":                                 "unknown service",
		"a: {image: i, depends_on: [b]}, b: {image: i, depends_on: [a]}": "cycle",
		"a: {image: '${GO_COMPOSE_REQUIRED:?missing}'}":                  "interpolation",
		"a: {}": "image",
	} {
		_, _, err := Parse([]byte("services: {" + input + "}"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", input, err, want)
		}
	}
}

func TestContainerName(t *testing.T) {
	t.Setenv("DB_NAME", "dev-mysql")
	t.Setenv("COMPOSE_PROFILES", "")
	plan, _, err := Parse([]byte(`services:
  mysql: {image: "mysql:8.4", container_name: "${DB_NAME}"}
  app: {image: demo, container_name: app, depends_on: [mysql]}
  spare: {image: demo, container_name: dev-mysql, profiles: [disabled]}
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || plan[0].Name != "mysql" || plan[0].ContainerName != "dev-mysql" || plan[1].Depends[0] != "mysql" {
		t.Fatal(plan)
	}
}

func TestInvalidContainerName(t *testing.T) {
	for _, input := range []string{
		"mysql: {image: db, container_name: ''}",
		"mysql: {image: db, container_name: true}",
		"mysql: {image: db, container_name: bad/name}",
		"mysql: {image: db, container_name: db.}",
		"mysql: {image: db, container_name: " + strings.Repeat("a", 64) + "}",
		"mysql: {image: db, container_name: APP}, app: {image: demo}",
		"mysql: {image: db, container_name: shared}, app: {image: demo, container_name: SHARED}",
	} {
		_, _, err := Parse([]byte("services: {" + input + "}"))
		if err == nil || !strings.Contains(err.Error(), ".container_name:") {
			t.Errorf("%s: %v", input, err)
		}
	}
}

func TestServiceShmSize(t *testing.T) {
	t.Setenv("SHM_CAPACITY", "256m")
	for input, want := range map[string]int64{
		"65536":             65536,
		"'64KB'":            64 << 10,
		"'${SHM_CAPACITY}'": 256 << 20,
		"128MiB":            128 << 20,
		"1.5g":              1536 << 20,
	} {
		plan, _, err := Parse([]byte("services:\n  app: {image: demo, shm_size: " + input + "}\n  other: {image: other}"))
		if err != nil {
			t.Errorf("%s: %v", input, err)
			continue
		}
		if plan[0].ShmSize != want || plan[1].ShmSize != 0 {
			t.Errorf("%s: got %d and %d", input, plan[0].ShmSize, plan[1].ShmSize)
		}
	}
}

func TestInvalidShmSize(t *testing.T) {
	for _, input := range []string{"0", "-1", "null", "false", "[]", "1bogus", "99999999999999999g", "16m, volumes: [/dev/shm]", "16m, volumes: [/dev]", "16m, volumes: [/dev/shm/data]"} {
		_, _, err := Parse([]byte("services: {app: {image: demo, shm_size: " + input + "}}"))
		if err == nil || !strings.Contains(err.Error(), "services.app.shm_size") {
			t.Errorf("%s: %v", input, err)
		}
	}
}

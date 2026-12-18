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

package compose

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDotenvAndProfiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv("GC_HOST", "shell")
	write(".env", "GC_HOST=dotenv\nGC_TAG=one\nCOMPOSE_PROFILES=tools\n")
	write("app.env", "A=base\nB=base\n")
	write("extra.env", "B=last\n")
	custom := write("local.env", "GC_TAG=two\n")
	data := []byte(`services:
  app:
    image: "busybox:${GC_TAG}"
    env_file: [app.env,extra.env]
    environment:
      A: "$GC_HOST"
      C: "${GC_UNSET:-fallback}"
    command: ["sh","-c","echo $$A"]
  tools:
    profiles: [tools]
    image: busybox
  skipped:
    profiles: [other]
    image: busybox
    env_file: does-not-exist
    ports: ["9000:80"]
`)
	t.Setenv("COMPOSE_PROFILES", "tools")
	plan, _, err := ParseAt(data, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || plan[1].Name != "tools" || plan[0].Image != "busybox:one" || plan[0].Command[2] != "echo $A" || !slices.Equal(plan[0].Env, []string{"A=shell", "B=last", "C=fallback"}) {
		t.Fatal(plan)
	}
	plan, _, err = Options{EnvFiles: []string{custom}, Profiles: []string{"none"}}.Parse(data, dir)
	if err != nil || len(plan) != 1 || plan[0].Image != "busybox:two" {
		t.Fatal(plan, err)
	}
	if _, _, err = (Options{Profiles: []string{"*"}}).Parse(data, dir); err == nil || !strings.Contains(err.Error(), "does-not-exist") {
		t.Fatal(err)
	}
}

func TestLifecycleConfig(t *testing.T) {
	plan, _, err := Parse([]byte(`services:
  db:
    image: postgres
    restart: on-failure:2
    healthcheck:
      test: [CMD, pg_isready]
      interval: 2s
      timeout: 500ms
      retries: 4
      start_period: 10s
      start_interval: 1s
  app:
    image: busybox
    depends_on:
      db: {condition: service_healthy}
`))
	if err != nil {
		t.Fatal(err)
	}
	h := plan[0].Health
	if h.Args[0] != "pg_isready" || h.Timeout != 500*time.Millisecond || h.Interval != 2*time.Second || h.Retries != 4 || h.StartPeriod != 10*time.Second || h.StartInterval != time.Second || plan[0].MaxRetries != 2 || plan[1].Conditions["db"] != "service_healthy" {
		t.Fatal(plan, h)
	}
}

func TestInvalidLifecycle(t *testing.T) {
	for _, field := range []string{"restart: always:2", "restart: on-failure:-1", "healthcheck: {test: [CMD]}", "healthcheck: {test: check, interval: 0s}", "depends_on: {db: {condition: service_healthy}}", "depends_on: {db: {condition: unknown}}"} {
		if _, _, err := Parse([]byte("services: {db: {image: db}, app: {image: app, " + field + "}}")); err == nil {
			t.Fatal(field)
		}
	}
}

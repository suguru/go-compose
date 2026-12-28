package runner

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-linux/oci"
	"github.com/suguru/go-compose/internal/compose"
)

func TestBuildImageOffline(t *testing.T) {
	dir := t.TempDir()
	dockerfile := `FROM scratch AS app
ARG MSG
ENV MESSAGE=$MSG
COPY Dockerfile /recipe
CMD ["/demo"]
FROM scratch
CMD ["/other"]
`
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0600); err != nil {
		t.Fatal(err)
	}
	s := compose.Service{Name: "demo", Build: &compose.Build{Context: dir, Target: "app", Args: map[string]string{"MSG": "hello"}}}
	opts := oci.Options{CacheDir: t.TempDir()}
	image, err := PullNever.buildImage(t.Context(), s, silent{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	cfg := image.Config()
	if !slices.Equal(cfg.Cmd, []string{"/demo"}) || !slices.Contains(cfg.Env, "MESSAGE=hello") {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestBuildFailureAndCancellation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM example.invalid/demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	plan := []compose.Service{{Name: "api", Image: "ignored", Build: &compose.Build{Context: dir}}}
	err := PullNever.Run(t.Context(), plan, silent{})
	if err == nil || !strings.Contains(err.Error(), "services.api.build") {
		t.Fatalf("expected build failure, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := PullNever.Build(ctx, plan, silent{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestBuildCustomDockerfile(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docker/compose"), 0755); err != nil {
		t.Fatal(err)
	}
	const file = "docker/compose/Dockerfile.opensearch"
	for name, data := range map[string]string{
		"Dockerfile":              "invalid root recipe",
		"Dockerfile.dockerignore": "input",
		".dockerignore":           "input",
		"input":                   "from context root",
		file:                      "FROM scratch\nCOPY input /input\nCMD [\"/custom\"]\n",
		file + ".dockerignore":    "# override root rules\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	plan, _, err := compose.ParseAt([]byte(`services:
  search:
    build:
      context: .
      dockerfile: ./docker/compose/Dockerfile.opensearch
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	opts := oci.Options{CacheDir: t.TempDir()}
	image, err := PullNever.buildImage(t.Context(), plan[0], silent{}, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	if !slices.Equal(image.Config().Cmd, []string{"/custom"}) {
		t.Fatal("wrong Dockerfile selected")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "Dockerfile")); err != nil || string(data) != "invalid root recipe" {
		t.Fatalf("root Dockerfile changed: %q, %v", data, err)
	}
	if err := os.Remove(filepath.Join(dir, file+".dockerignore")); err != nil {
		t.Fatal(err)
	}
	if _, err := PullNever.buildImage(t.Context(), plan[0], silent{}, opts); err == nil || !strings.Contains(err.Error(), "input") {
		t.Fatalf("expected .dockerignore to exclude input, got %v", err)
	}
}

func TestBuildRejectsDockerfileSymlinkOutsideContext(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "recipe")
	if err := os.WriteFile(outside, []byte("FROM scratch\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "custom")); err != nil {
		t.Fatal(err)
	}
	s := compose.Service{Name: "search", Build: &compose.Build{Context: dir, Dockerfile: "custom"}}
	err := PullNever.Build(t.Context(), []compose.Service{s}, silent{})
	if err == nil || !strings.Contains(err.Error(), "services.search.build") || !strings.Contains(err.Error(), "custom") {
		t.Fatalf("expected Dockerfile error, got %v", err)
	}
}

type partialLog struct {
	io.Writer
	flushed chan struct{}
}

func (l partialLog) Flush() {
	select {
	case l.flushed <- struct{}{}:
	default:
	}
}

func TestBuildLogsFlushBeforeCompletion(t *testing.T) {
	stdout := partialLog{io.Discard, make(chan struct{}, 1)}
	stderr := partialLog{io.Discard, make(chan struct{}, 1)}
	stop := streamBuildLogs(stdout, stderr)
	defer stop()
	for _, log := range []partialLog{stdout, stderr} {
		select {
		case <-log.flushed:
		case <-time.After(3 * time.Second):
			t.Fatal("no flush during build")
		}
	}
}

func TestStageContextSkipsUnusedInputs(t *testing.T) {
	for _, tc := range []struct {
		step        string
		scan, whole bool
	}{
		{"RUN echo hello", false, false},
		{"RUN --network=none echo hello", false, false},
		{"COPY --from=other /bin/app /app", false, false},
		{"COPY . /app", true, true},
		{"COPY $INPUT /app", true, true},
		{"ADD src /app", true, false},
		{"RUN --mount=type=bind,target=/src ls /src", true, true},
	} {
		dir := t.TempDir()
		for name, data := range map[string]string{
			"docker/Custom":              "FROM scratch\n" + tc.step + "\n",
			".dockerignore":              "src\n",
			"docker/Custom.dockerignore": "vendor\ncache\n!cache/keep\n",
			"vendor/huge":                "x", "cache/keep": "included", "cache/skip": "ignored", "src": "input",
		} {
			file := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var log strings.Builder
		dst := filepath.Join(t.TempDir(), "context")
		inputs, err := readBuildInputs(dir, "docker/Custom")
		if err != nil {
			t.Fatal(err)
		}
		defer inputs.root.Close()
		if err := inputs.stage(t.Context(), dst, &log); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]bool{"Dockerfile": true, "vendor": false, "cache/skip": false, "cache/keep": tc.whole, "src": tc.scan} {
			_, err := os.Stat(filepath.Join(dst, name))
			if (err == nil) != want {
				t.Errorf("%s: %s want present=%t, err=%v", tc.step, name, want, err)
			}
		}
		if strings.Contains(log.String(), "Context ready") != tc.scan {
			t.Error(tc.step, log.String())
		}
	}
}

func TestBuildNetworkPolicy(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\nCMD [\"/demo\"]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		policy     PullPolicy
		mode, want string
	}{
		{PullMissing, "", "public"},
		{PullAlways, "default", "public"},
		{PullAlways, "none", "none"},
		{PullNever, "default", "none"},
	} {
		svc := compose.Service{Name: "app", Build: &compose.Build{Context: dir, Network: tc.mode, AllowPrivateHosts: []string{"vpn.example"}}}
		rec := new(pullRecorder)
		image, err := tc.policy.buildImage(t.Context(), svc, rec, oci.Options{CacheDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		image.Close()
		if !strings.Contains(rec.log.String(), "RUN network: "+tc.want) {
			t.Errorf("%v: %s", tc, rec.log.String())
		}
		if got := strings.Contains(rec.log.String(), "RUN private hosts: vpn.example"); got != (tc.want == "public") {
			t.Errorf("%v: private hosts allowed=%t: %s", tc, got, rec.log.String())
		}
	}
}

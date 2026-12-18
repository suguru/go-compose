package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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

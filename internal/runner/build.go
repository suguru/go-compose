package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/goccy/go-linux/oci"
	"github.com/suguru/go-compose/internal/compose"
	buildkit "github.com/suguru/go-linux-buildkit"
)

// Build prepares local images without opening volumes or starting services.
func (p PullPolicy) Build(ctx context.Context, plan []compose.Service, view Observer) error {
	if !p.Valid() {
		return fmt.Errorf("invalid pull policy %q", p)
	}
	for _, s := range plan {
		if s.Build == nil {
			continue
		}
		image, err := p.forService(s.PullPolicy).buildImage(ctx, s, view, oci.Options{})
		if err != nil {
			return err
		}
		if err := image.Close(); err != nil {
			return err
		}
		view.State(s.Name, "built")
	}
	return nil
}

func (p PullPolicy) buildImage(ctx context.Context, s compose.Service, view Observer, opts oci.Options) (image *oci.Image, err error) {
	view.State(s.Name, "building")
	defer func() {
		if err != nil {
			err = fmt.Errorf("services.%s.build: %w", s.Name, err)
		}
	}()
	dir, err := os.MkdirTemp("", "go-compose-build-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	stdout, stderr := view.Output(s.Name, false), view.Output(s.Name, true)
	defer flush(stdout, stderr)
	result, err := buildkit.Build(ctx, buildkit.Options{
		ContextDir: s.Build.Context, Target: s.Build.Target, BuildArgs: s.Build.Args,
		OutputDir: filepath.Join(dir, "image"), Pull: p != PullNever,
		Stdout: stdout, Stderr: stderr,
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return oci.Load(result.OutputDir, opts)
}

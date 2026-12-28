package runner

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/goccy/go-linux/oci"
	"github.com/moby/patternmatcher"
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
	stdout, stderr := view.Output(s.Name, false), view.Output(s.Name, true)
	stop := streamBuildLogs(stdout, stderr)
	defer stop()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file := s.Build.Dockerfile
	if file == "" {
		file = "Dockerfile"
	}
	fmt.Fprintf(stdout, "Checking build inputs for %q\n", file)
	inputs, err := readBuildInputs(s.Build.Context, file)
	if err != nil {
		return nil, fmt.Errorf("dockerfile %q: %w", file, err)
	}
	defer inputs.root.Close()
	cache, err := inputs.cachePath(ctx, s.Build, opts, stdout)
	if err != nil {
		return nil, err
	}
	if !s.Build.NoCache && p != PullAlways && s.PullPolicy != "build" {
		if hit := cachedBuild(cache, opts); hit != nil {
			fmt.Fprintln(stdout, "Using cached build image")
			view.State(s.Name, "cached")
			return hit, nil
		}
	}
	dir, err := os.MkdirTemp("", "go-compose-build-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	contextDir := s.Build.Context
	fmt.Fprintf(stdout, "Preparing build context %q\n", contextDir)
	if file != "Dockerfile" {
		contextDir = filepath.Join(dir, "context")
		if err := inputs.stage(ctx, contextDir, stdout); err != nil {
			return nil, fmt.Errorf("dockerfile %q: %w", file, err)
		}
	}
	if s.Build.Target != "" {
		fmt.Fprintf(stdout, "Building %q (target %q)\n", file, s.Build.Target)
	} else {
		fmt.Fprintf(stdout, "Building %q\n", file)
	}
	network := p != PullNever && s.Build.Network != "none"
	var privateHosts []string
	if network {
		fmt.Fprintln(stdout, "RUN network: public")
		privateHosts = s.Build.AllowPrivateHosts
		if len(privateHosts) > 0 {
			fmt.Fprintf(stdout, "RUN private hosts: %s\n", strings.Join(privateHosts, ", "))
		}
	} else {
		fmt.Fprintln(stdout, "RUN network: none")
	}
	result, err := buildkit.Build(withPullLog(ctx, stdout), buildkit.Options{
		ContextDir: contextDir, Target: s.Build.Target, BuildArgs: s.Build.Args,
		OutputDir: filepath.Join(dir, "image"), Pull: p != PullNever, Network: network,
		AllowPrivateHosts: privateHosts, Stdout: stdout, Stderr: stderr,
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	flush(stdout, stderr)
	fmt.Fprintln(stdout, "Loading built image")
	image, err = oci.Load(result.OutputDir, opts)
	if err != nil {
		return nil, err
	}
	if err := saveBuild(cache, result.ManifestDigest.String()); err != nil {
		fmt.Fprintf(stderr, "Could not save build cache: %v\n", err)
	}
	return image, nil
}

// RUN commands can print progress without a newline. Drain partial lines
// while the builder is busy, and join the flusher before changing state.
func streamBuildLogs(stdout, stderr io.Writer) func() {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				flush(stdout, stderr)
				return
			case <-ticker.C:
				flush(stdout, stderr)
			}
		}
	}()
	return func() { close(stop); <-done }
}

// go-linux-buildkit reads only Dockerfile and Dockerfile.dockerignore at
// the context root. Stage those names privately, keeping COPY paths intact.
func (c *buildContext) stage(ctx context.Context, dst string, log io.Writer) error {
	root, inputs, matcher := c.root, c.inputs, c.matcher
	if err := os.Mkdir(dst, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dst, "Dockerfile"), c.recipe, c.mode.Perm()); err != nil {
		return err
	}
	if c.ignoreName != "" {
		if err := os.WriteFile(filepath.Join(dst, c.ignoreName), c.ignore, 0600); err != nil {
			return err
		}
	}
	if inputs != nil && len(inputs) == 0 {
		fmt.Fprintln(log, "No local build inputs, skipping context scan")
		return ctx.Err()
	}
	start := time.Now()
	last := start
	var scanned, files, skipped int
	staged, err := os.Stat(dst)
	if err != nil {
		return err
	}
	source := root.FS()
	if inputs != nil {
		fmt.Fprintln(log, "Staging selected Dockerfile inputs")
		source = inputFS{source, inputs}
	} else {
		fmt.Fprintln(log, "Scanning full build context")
	}
	err = fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if name == ".dockerignore" {
			if _, err := os.Lstat(filepath.Join(dst, name)); err == nil {
				return nil // Root ignore rules already copied.
			}
		}
		if name == "Dockerfile" || name == "Dockerfile.dockerignore" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		scanned++
		if time.Since(last) >= time.Second {
			last = time.Now()
			fmt.Fprintf(log, "Context (%s) scanned %d, staged %d, skipped %d  %q\n", last.Sub(start).Round(time.Second), scanned, files, skipped, name)
		}
		ignored, err := matcher.MatchesOrParentMatches(name)
		if err != nil {
			return err
		}
		if ignored {
			if !entry.IsDir() {
				skipped++
				return nil
			}
			if canPrune(matcher, name) {
				skipped++
				return fs.SkipDir
			}
		}
		target := filepath.Join(dst, name)
		switch {
		case entry.IsDir():
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if os.SameFile(info, staged) {
				return fmt.Errorf("temporary build directory must be outside context")
			}
			return os.Mkdir(target, info.Mode().Perm()|0700)
		case entry.Type()&fs.ModeSymlink != 0:
			files++
			link, err := root.Readlink(name)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case entry.Type().IsRegular():
			files++
			// Avoid copying large contexts when the temporary directory is on the same volume.
			if os.Link(filepath.Join(root.Name(), name), target) == nil {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			return copyBuildFile(root, name, target, info.Mode())
		}
		return nil
	})
	if err == nil {
		fmt.Fprintf(log, "Context ready: staged %d, skipped %d in %s\n", files, skipped, time.Since(start).Round(time.Millisecond))
	}
	return err
}

// A negated pattern may restore a descendant of an ignored directory.
func canPrune(m *patternmatcher.PatternMatcher, dir string) bool {
	for _, p := range m.Patterns() {
		if !p.Exclusion() {
			continue
		}
		prefix := p.String()
		if i := strings.IndexAny(prefix, "*?[\\"); i >= 0 {
			prefix = prefix[:i]
		}
		if strings.HasPrefix(prefix, dir+"/") || strings.HasPrefix(dir+"/", prefix) {
			return false
		}
	}
	return true
}

func copyBuildFile(root *os.Root, name, dst string, mode fs.FileMode) error {
	in, err := root.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode.Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		return closeErr
	}
	return err
}

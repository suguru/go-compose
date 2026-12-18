package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/goccy/go-linux/oci"
	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
	"github.com/opencontainers/go-digest"
	"github.com/suguru/go-compose/internal/compose"
)

type buildContext struct {
	root           *os.Root
	recipe, ignore []byte
	mode           fs.FileMode
	ignoreName     string
	matcher        *patternmatcher.PatternMatcher
	inputs         buildInputs
}

func readBuildInputs(dir, file string) (*buildContext, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	c := &buildContext{root: root}
	if err := c.read(file); err != nil {
		root.Close()
		return nil, err
	}
	return c, nil
}

func (c *buildContext) read(file string) error {
	for _, name := range []string{file, file + ".dockerignore", ".dockerignore"} {
		info, err := c.root.Stat(name)
		if name != file && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", name)
		}
		data, err := c.root.ReadFile(name)
		if err != nil {
			return err
		}
		if name == file {
			c.recipe, c.mode = data, info.Mode()
			c.inputs = dockerfileInputs(data)
			continue
		}
		c.ignore, c.ignoreName = data, "Dockerfile.dockerignore"
		if name == ".dockerignore" {
			c.ignoreName = name
		}
		break
	}
	rules, err := ignorefile.ReadAll(bytes.NewReader(c.ignore))
	if err != nil {
		return err
	}
	c.matcher, err = patternmatcher.New(rules)
	return err
}

// Hash content rather than mtimes. JSON sorts argument keys. Only the hash
// and the OCI manifest digest are persisted, never build argument values.
func (c *buildContext) cachePath(ctx context.Context, b *compose.Build, opts oci.Options, log io.Writer) (string, error) {
	base := opts.CacheDir
	if base == "" {
		dir, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(dir, "go-compose")
	}
	h := sha256.New()
	fmt.Fprintf(h, "v1 linux/arm64 %q %q %q %q %o %x %x\n", b.Dockerfile, b.Target, b.Network, c.ignoreName, c.mode, sha256.Sum256(c.recipe), sha256.Sum256(c.ignore))
	if err := json.NewEncoder(h).Encode(b.Args); err != nil {
		return "", err
	}
	source := c.root.FS()
	if c.inputs != nil {
		source = inputFS{source, c.inputs}
	}
	last := time.Now()
	var count int
	var buf []byte
	err := fs.WalkDir(source, ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if name == "." {
			return nil
		}
		ignored, err := c.matcher.MatchesOrParentMatches(name)
		if err != nil {
			return err
		}
		if ignored {
			if e.IsDir() && canPrune(c.matcher, name) {
				return fs.SkipDir
			}
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		count++
		if time.Since(last) >= time.Second {
			fmt.Fprintf(log, "Checking cache: %d entries %q\n", count, name)
			last = time.Now()
		}
		fmt.Fprintf(h, "%q %o ", name, info.Mode())
		switch {
		case info.Mode().IsRegular():
			f, err := c.root.Open(name)
			if err != nil {
				return err
			}
			defer f.Close()
			sum := sha256.New()
			if buf == nil {
				buf = make([]byte, 128*1024)
			}
			for {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				n, err := f.Read(buf)
				sum.Write(buf[:n])
				if err == io.EOF {
					break
				}
				if err != nil {
					return err
				}
			}
			fmt.Fprintf(h, "%x", sum.Sum(nil))
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := c.root.Readlink(name)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%q", link)
		}
		fmt.Fprintln(h)
		return nil
	})
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "builds", fmt.Sprintf("%x", h.Sum(nil))), nil
}

// oci.Load already stores the converted image by its manifest digest.
func cachedBuild(path string, opts oci.Options) *oci.Image {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	id, err := digest.Parse(string(raw))
	if err != nil || id.Algorithm() != digest.SHA256 {
		return nil
	}
	image, err := oci.Open(id.String(), opts)
	if err != nil {
		return nil
	}
	return image
}

func saveBuild(path, id string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".build-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(id); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

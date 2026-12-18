package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/goccy/go-linux/oci"
)

type PullPolicy string

const (
	PullMissing PullPolicy = "missing"
	PullAlways  PullPolicy = "always"
	PullNever   PullPolicy = "never"
)

func (p PullPolicy) Valid() bool {
	return p == PullMissing || p == PullAlways || p == PullNever
}

func (p PullPolicy) forService(policy string) PullPolicy {
	if p == PullMissing && PullPolicy(policy).Valid() {
		return PullPolicy(policy)
	}
	return p
}

func (p PullPolicy) pullImage(ctx context.Context, name, ref string, view Observer) (*oci.Image, error) {
	out := view.Output(name, false)
	defer flush(out)
	var started time.Time
	image, err := p.resolve(withPullLog(ctx, out), ref, oci.Options{}, func(state string) {
		view.State(name, state)
		if state == "pulling" {
			started = time.Now()
			fmt.Fprintf(out, "Pulling %s\n", ref)
		}
	})
	if err == nil && !started.IsZero() {
		fmt.Fprintf(out, "Pulled %s in %s\n", ref, time.Since(started).Round(time.Millisecond))
	}
	return image, err
}

// go-linux treats the tag in repo:tag@digest as part of the repository.
// Use the digest for both the registry request and cache identity.
func registryRef(ref string) string {
	if !strings.Contains(ref, "@") {
		return ref
	}
	parsed, err := reference.Parse(ref)
	if canonical, ok := parsed.(reference.Canonical); err == nil && ok {
		return canonical.Name() + "@" + canonical.Digest().String()
	}
	return ref
}

func (p PullPolicy) resolve(ctx context.Context, ref string, opts oci.Options, state func(string)) (*oci.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ref = registryRef(ref)
	if p != PullAlways {
		// Open alone also accepts partial image IDs. Require a reference match
		// so a short repository name like "abc" can't run an unrelated image.
		_, err := oci.FindReference(ref, opts)
		if err == nil {
			var image *oci.Image
			image, err = oci.Open(ref, opts)
			if err == nil {
				state("cached")
				return image, nil
			}
		}
		if !errors.Is(err, oci.ErrNotCached) {
			return nil, fmt.Errorf("open cache: %w", err)
		}
		if p == PullNever {
			return nil, fmt.Errorf("--pull never: %w (run up --pull missing to populate the cache)", err)
		}
	}
	state("pulling")
	return oci.Pull(ctx, ref, opts)
}

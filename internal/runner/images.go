package runner

import (
	"context"
	"errors"
	"fmt"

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

func (p PullPolicy) resolve(ctx context.Context, ref string, opts oci.Options, state func(string)) (*oci.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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

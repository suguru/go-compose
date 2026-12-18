// Package runner owns the lifetime of one foreground stack.
package runner

import (
	"context"
	"fmt"
	"io"

	linux "github.com/goccy/go-linux"
	"github.com/goccy/go-linux/oci"
	"github.com/suguru/go-compose/internal/compose"
)

type Observer interface {
	State(name, state string)
	Output(name string, stderr bool) io.Writer
}
type Sampler interface {
	Sample(ctx context.Context, name string, vm *linux.Machine)
}
type process interface {
	Wait() error
	Stop(context.Context) error
}
type startFunc func(context.Context, compose.Service) (process, io.Closer, error)

func (policy PullPolicy) Run(ctx context.Context, plan []compose.Service, view Observer) error {
	if !policy.Valid() {
		return fmt.Errorf("invalid pull policy %q", policy)
	}
	mounts := map[string][]linux.Mount{}
	for _, s := range plan {
		for i, v := range s.Volumes {
			dir, err := openVolume(v)
			if err != nil {
				return fmt.Errorf("services.%s.volumes[%d]: %w", s.Name, i, err)
			}
			defer dir.Close()
			mounts[s.Name] = append(mounts[s.Name], linux.Mount{Path: v.Target, FS: dir, ReadOnly: v.ReadOnly})
		}
	}
	images := map[string]*oci.Image{}
	references := map[string]*oci.Image{}
	var network linux.Network
	for _, s := range plan {
		if s.Build != nil {
			image, err := policy.buildImage(ctx, s, view, oci.Options{})
			if err != nil {
				return err
			}
			defer image.Close()
			images[s.Name] = image
		} else if image := references[s.Image]; image != nil {
			images[s.Name] = image
		} else {
			image, err := policy.resolve(ctx, s.Image, oci.Options{}, func(state string) { view.State(s.Name, state) })
			if err != nil {
				return fmt.Errorf("%s: image %s: %w", s.Name, s.Image, err)
			}
			defer image.Close()
			references[s.Image] = image
			images[s.Name] = image
		}
		view.State(s.Name, "prepared")
	}
	return supervise(ctx, plan, view, func(ctx context.Context, s compose.Service) (process, io.Closer, error) {
		vm, err := linux.New(linux.Config{
			Image:   images[s.Name],
			Mounts:  mounts[s.Name],
			Process: linux.ProcessConfig{Env: s.Env, WorkDir: s.Dir},
			Network: linux.NetworkConfig{Join: &network, Name: s.Name},
		})
		if err != nil {
			return nil, nil, err
		}
		for _, p := range s.Ports {
			_, err = vm.Publish("tcp", fmt.Sprintf("127.0.0.1:%d", p.Host), fmt.Sprintf("127.0.0.1:%d", p.Guest))
			if err != nil {
				return nil, vm, err
			}
		}
		cmd := vm.Entrypoint(s.Command...)
		cmd.Stdout = view.Output(s.Name, false)
		cmd.Stderr = view.Output(s.Name, true)
		if err = cmd.Start(ctx); err != nil {
			return nil, vm, err
		}
		if sampler, ok := view.(Sampler); ok {
			go sampler.Sample(ctx, s.Name, vm)
		}
		return &loggedProcess{cmd, vm}, vm, nil
	})
}

type loggedProcess struct {
	*linux.Cmd
	vm *linux.Machine
}

func (p *loggedProcess) Probe(ctx context.Context, args []string) error {
	return p.vm.Command(args[0], args[1:]...).Run(ctx)
}

func (p *loggedProcess) Wait() error {
	defer flush(p.Stdout, p.Stderr)
	return p.Cmd.Wait()
}

func flush(outputs ...io.Writer) {
	for _, out := range outputs {
		if f, ok := out.(interface{ Flush() }); ok {
			f.Flush()
		}
	}
}

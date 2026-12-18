// Package runner owns the lifetime of one foreground stack.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"

	linux "github.com/goccy/go-linux"
	"github.com/goccy/go-linux/oci"
	"github.com/suguru/go-compose/internal/compose"
)

type Observer interface {
	State(name, state string)
	Output(name string, stderr bool) io.Writer
}
type portObserver interface {
	PortError(name string, port compose.Port, err error)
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
	files := map[string][]fileMount{}
	for _, s := range plan {
		for i, v := range s.Volumes {
			if v.Anonymous {
				tmp, err := os.MkdirTemp("", "go-compose-volume-*")
				if err != nil {
					return fmt.Errorf("services.%s.volumes[%d]: %w", s.Name, i, err)
				}
				defer os.RemoveAll(tmp)
				v.HostPath = tmp
			}
			mount, err := openVolume(v)
			if err != nil {
				return fmt.Errorf("services.%s.volumes[%d]: %w", s.Name, i, err)
			}
			defer mount.Close()
			mounts[s.Name] = append(mounts[s.Name], mount.Mount)
			if mount.isFile {
				files[s.Name] = append(files[s.Name], fileMount{index: i, source: mount.Path + "/file", target: v.Target})
			}
		}
	}
	images := map[string]*oci.Image{}
	type reference struct {
		image  string
		policy PullPolicy
	}
	references := map[reference]*oci.Image{}
	var network linux.Network
	for _, s := range plan {
		effective := policy.forService(s.PullPolicy)
		key := reference{registryRef(s.Image), effective}
		if s.Build != nil {
			image, err := effective.buildImage(ctx, s, view, oci.Options{})
			if err != nil {
				return err
			}
			defer image.Close()
			images[s.Name] = image
		} else if image := references[key]; image != nil {
			images[s.Name] = image
		} else {
			image, err := effective.pullImage(ctx, s.Name, s.Image, view)
			if err != nil {
				return fmt.Errorf("%s: image %s: %w", s.Name, s.Image, err)
			}
			defer image.Close()
			references[key] = image
			images[s.Name] = image
		}
		view.State(s.Name, "prepared")
	}
	tools := sync.OnceValues(func() ([]byte, error) { return mountTools(ctx) })
	return supervise(ctx, plan, view, func(ctx context.Context, s compose.Service) (process, io.Closer, error) {
		image := serviceImage{images[s.Name], s.UnsetEnv}
		cfg := image.Config()
		args := program(s, cfg)
		if len(args) == 0 || args[0] == "" {
			return nil, nil, fmt.Errorf("services.%s: no executable after command and entrypoint overrides", s.Name)
		}
		netConfig := linux.NetworkConfig{Join: &network, Name: s.Name}
		if s.ContainerName != "" {
			netConfig.Name = s.ContainerName
			if !strings.EqualFold(s.Name, s.ContainerName) {
				netConfig.Aliases = []string{s.Name}
			}
		}
		processConfig, limits := guestConfig(s, args)
		vm, err := linux.New(linux.Config{
			Limits:  limits,
			Image:   image,
			Mounts:  mounts[s.Name],
			Process: processConfig,
			Network: netConfig,
		})
		if err != nil {
			return nil, nil, err
		}
		if processConfig.User == "" {
			dirs := writableDirectories(s.Volumes, mounts[s.Name])
			if err := prepareVolumeOwner(ctx, vm, image, dirs, needsPostgresUID(s, args, cfg.Env)); err != nil {
				return nil, vm, fmt.Errorf("services.%s: prepare volume ownership: %w", s.Name, err)
			}
		}
		if needsMySQLLogDir(s, processConfig) {
			if err := prepareMySQLLogDir(ctx, vm); err != nil {
				return nil, vm, fmt.Errorf("services.%s: %w", s.Name, err)
			}
		}
		if len(files[s.Name]) > 0 || s.ShmSize > 0 {
			data, err := tools()
			if err != nil {
				return nil, vm, fmt.Errorf("services.%s: load mount tools: %w", s.Name, err)
			}
			if err := setupMounts(ctx, vm, s, files[s.Name], data); err != nil {
				return nil, vm, err
			}
		}
		for _, p := range s.Ports {
			_, err = vm.Publish("tcp", fmt.Sprintf("127.0.0.1:%d", p.Host), fmt.Sprintf("127.0.0.1:%d", p.Guest))
			if err != nil {
				var op *net.OpError
				if !errors.As(err, &op) || op.Op != "listen" {
					return nil, vm, err
				}
				if observer, ok := view.(portObserver); ok {
					observer.PortError(s.Name, p, op.Err)
				}
				fmt.Fprintf(view.Output(s.Name, true), "port %s bind error: %v\n", p, op.Err)
			}
		}
		args = withUlimits(s.Ulimits, args)
		cmd := vm.Command(args[0], args[1:]...)
		cmd.Stdout = view.Output(s.Name, false)
		cmd.Stderr = view.Output(s.Name, true)
		if err = cmd.Start(ctx); err != nil {
			return nil, vm, err
		}
		if sampler, ok := view.(Sampler); ok {
			go sampler.Sample(ctx, s.Name, vm)
		}
		return &loggedProcess{cmd, vm, s.Ulimits}, vm, nil
	})
}

// Mount once per guest so the service and probes share the same tmpfs.
func mountShm(ctx context.Context, vm *linux.Machine, tool string, size int64) error {
	options := fmt.Sprintf("nosuid,nodev,noexec,mode=1777,size=%d", size)
	for _, cmd := range []*linux.Cmd{
		vm.Command(tool, "mkdir", "-p", "/dev/shm"),
		vm.Command(tool, "mount", "-t", "tmpfs", "-o", options, "shm", "/dev/shm"),
	} {
		cmd.User, cmd.Dir = "0:0", "/"
		if out, err := cmd.CombinedOutput(ctx); err != nil {
			return fmt.Errorf("%s /dev/shm: %w %s", cmd.Args[1], err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

type loggedProcess struct {
	*linux.Cmd
	vm     *linux.Machine
	limits []compose.Ulimit
}

func (p *loggedProcess) Probe(ctx context.Context, args []string) error {
	args = withUlimits(p.limits, args)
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

// A non-null entrypoint replaces the image entrypoint and suppresses its CMD.
func program(s compose.Service, image linux.ImageConfig) []string {
	entry, cmd := image.Entrypoint, image.Cmd
	if s.Entrypoint != nil {
		entry, cmd = s.Entrypoint, nil
	}
	if s.Command != nil {
		cmd = s.Command
	}
	return slices.Concat(entry, cmd)
}

// Keep environment removals local to this service, even for shared images.
type serviceImage struct {
	linux.OCIImage
	unset []string
}

func (img serviceImage) Config() linux.ImageConfig {
	cfg := img.OCIImage.Config()
	if len(img.unset) > 0 {
		cfg.Env = slices.DeleteFunc(slices.Clone(cfg.Env), func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			return slices.Contains(img.unset, key)
		})
	}
	return cfg
}

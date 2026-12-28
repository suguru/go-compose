package compose

import (
	"fmt"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Build struct {
	NoCache                              bool
	Context, Dockerfile, Target, Network string
	Args                                 map[string]string
	// AllowPrivateHosts comes from the CLI, never from the Compose file.
	AllowPrivateHosts []string
}

func parseBuild(n *yaml.Node, dir, loc string) (*Build, error) {
	b := &Build{Context: "."}
	var err error
	if n.Kind == yaml.ScalarNode {
		b.Context, err = value(n, loc)
	} else {
		err = mapping(n, loc, func(key string, item *yaml.Node) error {
			field := loc + "." + key
			switch key {
			case "context":
				v, err := value(item, field)
				b.Context = v
				return err
			case "no_cache":
				if item.Tag != "!!bool" {
					return fmt.Errorf("%s: expected boolean", field)
				}
				return item.Decode(&b.NoCache)
			case "network":
				mode, err := value(item, field)
				if err != nil || mode != "default" && mode != "none" {
					return fmt.Errorf("%s: expected default or none", field)
				}
				b.Network = mode
			case "target":
				v, err := value(item, field)
				b.Target = v
				return err
			case "dockerfile":
				v, err := value(item, field)
				if err != nil {
					return err
				}
				if !filepath.IsLocal(v) || filepath.Clean(v) == "." || strings.TrimSpace(v) == "" || strings.Contains(v, "://") || strings.ContainsRune(v, 0) {
					return fmt.Errorf("%s: expected a file inside the build context", field)
				}
				b.Dockerfile = filepath.Clean(v)
			case "args":
				return b.parseArgs(item, field)
			default:
				if !strings.HasPrefix(key, "x-") {
					return fmt.Errorf("%s: unsupported", field)
				}
			}
			return nil
		})
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(b.Context) == "" || strings.Contains(b.Context, "://") || strings.HasPrefix(b.Context, "git@") {
		return nil, fmt.Errorf("%s.context: expected a local directory", loc)
	}
	if !filepath.IsAbs(b.Context) {
		b.Context = filepath.Join(dir, b.Context)
	}
	return b, nil
}

func (b *Build) parseArgs(n *yaml.Node, loc string) error {
	b.Args = map[string]string{}
	add := func(key, val string) error {
		if key == "" || strings.ContainsAny(key, "= \t\r\n\x00") {
			return fmt.Errorf("%s: invalid argument name", loc)
		}
		if _, exists := b.Args[key]; exists {
			return fmt.Errorf("%s: duplicate argument %q", loc, key)
		}
		b.Args[key] = val
		return nil
	}
	if n.Kind == yaml.SequenceNode {
		args, err := list(n, loc)
		if err != nil {
			return err
		}
		for _, arg := range args {
			key, val, ok := strings.Cut(arg, "=")
			if !ok {
				return fmt.Errorf("%s: expected NAME=value", loc)
			}
			if err := add(key, val); err != nil {
				return err
			}
		}
		return nil
	}
	return mapping(n, loc, func(key string, item *yaml.Node) error {
		val, err := value(item, loc+"."+key)
		if err != nil {
			return err
		}
		return add(key, val)
	})
}

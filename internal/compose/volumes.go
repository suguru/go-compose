package compose

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Volume struct {
	Source, Target  string
	Named, ReadOnly bool
	// HostPath is resolved against the Compose directory without creating it.
	HostPath string
}

func (v Volume) String() string {
	mode := "rw"
	if v.ReadOnly {
		mode = "ro"
	}
	return v.Source + ":" + v.Target + ":" + mode
}

func declarations(n *yaml.Node, names map[string]bool) error {
	return mapping(n, "volumes", func(name string, opts *yaml.Node) error {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("volumes: invalid name %q", name)
		}
		if opts.Tag != "!!null" && (opts.Kind != yaml.MappingNode || len(opts.Content) != 0) {
			return fmt.Errorf("volumes.%s: volume options unsupported", name)
		}
		if names[name] {
			return fmt.Errorf("volumes.%s: conflicting volume declaration across Compose files", name)
		}
		names[name] = true
		return nil
	})
}

func parseVolumes(n *yaml.Node, loc string) ([]Volume, error) {
	if n.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s: expected a list", loc)
	}
	var volumes []Volume
	for i, item := range n.Content {
		field := fmt.Sprintf("%s[%d]", loc, i)
		v, err := parseVolume(item, field)
		if err != nil {
			return nil, err
		}
		for _, other := range volumes {
			if other.Target == v.Target {
				return nil, fmt.Errorf("%s: duplicate mount target %s", field, v.Target)
			}
		}
		volumes = append(volumes, v)
	}
	return volumes, nil
}

func parseVolume(item *yaml.Node, loc string) (Volume, error) {
	var v Volume
	var kind string
	if item.Kind == yaml.MappingNode {
		err := mapping(item, loc, func(key string, n *yaml.Node) error {
			field := loc + "." + key
			var err error
			switch key {
			case "type":
				kind, err = value(n, field)
			case "source":
				v.Source, err = value(n, field)
			case "target":
				v.Target, err = value(n, field)
			case "read_only":
				if n.Tag != "!!bool" {
					return fmt.Errorf("%s: expected boolean", field)
				}
				err = n.Decode(&v.ReadOnly)
			default:
				return fmt.Errorf("%s: unsupported", field)
			}
			return err
		})
		if err != nil {
			return v, err
		}
		if kind != "bind" && kind != "volume" {
			return v, fmt.Errorf("%s.type: expected bind or volume", loc)
		}
	} else {
		raw, err := value(item, loc)
		if err != nil {
			return v, err
		}
		fields := strings.Split(raw, ":")
		if len(fields) < 2 || len(fields) > 3 {
			return v, fmt.Errorf("%s: expected SOURCE:TARGET[:ro|rw]", loc)
		}
		v.Source, v.Target = fields[0], fields[1]
		if len(fields) == 3 {
			if fields[2] != "rw" && fields[2] != "ro" {
				return v, fmt.Errorf("%s: expected ro or rw", loc)
			}
			v.ReadOnly = fields[2] == "ro"
		}
	}
	source := v.Source
	bind := filepath.IsAbs(source) || source == "." || source == ".." || strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../")
	if kind == "bind" && !bind || kind == "volume" && bind || !bind && !namePattern.MatchString(source) {
		return v, fmt.Errorf("%s.source: expected a directory path or volume name matching the mount type", loc)
	}
	v.Named = !bind
	v.Target = path.Clean(v.Target)
	if !path.IsAbs(v.Target) || v.Target == "/" || strings.Contains(v.Target, ",") {
		return v, fmt.Errorf("%s.target: expected absolute guest directory other than /", loc)
	}
	return v, nil
}

func resolveVolumes(volumes []Volume, declared map[string]bool, dir, bindDir, name, project string) error {
	for i := range volumes {
		v := &volumes[i]
		switch {
		case v.Named:
			if !declared[v.Source] {
				return fmt.Errorf("services.%s.volumes[%d]: undeclared volume %q", name, i, v.Source)
			}
			folder := "volumes"
			if project != "" {
				folder += "-" + project
			}
			v.HostPath = filepath.Join(dir, ".go-compose", folder, v.Source)
		case filepath.IsAbs(v.Source):
			v.HostPath = v.Source
		default:
			v.HostPath = filepath.Join(bindDir, v.Source)
		}
	}
	return nil
}

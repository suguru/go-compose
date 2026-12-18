package compose

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Volume struct {
	Source, Target             string
	Named, Anonymous, ReadOnly bool
	RequireExisting            bool
	// HostPath is resolved against the Compose directory without creating it.
	HostPath string
	Labels   map[string]string
}

func (v Volume) String() string {
	mode := "rw"
	if v.ReadOnly {
		mode = "ro"
	}
	if v.Anonymous {
		return "(anonymous):" + v.Target + ":" + mode
	}
	return v.Source + ":" + v.Target + ":" + mode
}

type volumeDeclaration struct {
	name, device       string
	labels             map[string]string
	external, readOnly bool
}

func declarations(n *yaml.Node, names map[string]volumeDeclaration, dir string) error {
	return mapping(n, "volumes", func(name string, opts *yaml.Node) error {
		loc := "volumes." + name
		if !namePattern.MatchString(name) {
			return fmt.Errorf("volumes: invalid name %q", name)
		}
		if _, exists := names[name]; exists {
			return fmt.Errorf("%s: conflicting volume declaration across Compose files", loc)
		}
		var decl volumeDeclaration
		var localOptions bool
		if opts.Tag != "!!null" {
			err := mapping(opts, loc, func(key string, item *yaml.Node) error {
				field := loc + "." + key
				switch key {
				case "name":
					v, err := value(item, field)
					if err != nil || !namePattern.MatchString(v) {
						return fmt.Errorf("%s: invalid local volume name", field)
					}
					decl.name = v
				case "driver":
					if item.Tag != "!!str" || item.Value != "local" {
						return fmt.Errorf("%s: only local is supported", field)
					}
					localOptions = true
				case "external":
					if item.Tag != "!!bool" {
						return fmt.Errorf("%s: expected boolean", field)
					}
					return item.Decode(&decl.external)
				case "labels":
					localOptions = true
					var err error
					decl.labels, err = volumeLabels(item, field)
					return err
				case "driver_opts":
					localOptions = true
					return decl.bindOptions(item, field, dir)
				default:
					if !strings.HasPrefix(key, "x-") {
						return fmt.Errorf("%s: unsupported", field)
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		if decl.external && localOptions {
			return fmt.Errorf("%s.external: only name may accompany external: true", loc)
		}
		names[name] = decl
		return nil
	})
}

func volumeLabels(n *yaml.Node, loc string) (map[string]string, error) {
	labels := map[string]string{}
	if n.Kind == yaml.SequenceNode {
		entries, err := list(n, loc)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			key, val, _ := strings.Cut(entry, "=")
			if key == "" {
				return nil, fmt.Errorf("%s: empty label name", loc)
			}
			labels[key] = val
		}
		return labels, nil
	}
	err := mapping(n, loc, func(key string, item *yaml.Node) error {
		if key == "" || strings.Contains(key, "=") {
			return fmt.Errorf("%s: invalid label name %q", loc, key)
		}
		val, err := value(item, loc+"."+key)
		labels[key] = val
		return err
	})
	return labels, err
}

// A local bind is a directory share. Never forward arbitrary mount flags to the host.
func (d *volumeDeclaration) bindOptions(n *yaml.Node, loc, dir string) error {
	var bind bool
	err := mapping(n, loc, func(key string, item *yaml.Node) error {
		field := loc + "." + key
		v, err := value(item, field)
		if err != nil {
			return err
		}
		switch key {
		case "type":
			if v != "none" {
				return fmt.Errorf("%s: expected none", field)
			}
		case "device":
			if strings.TrimSpace(v) == "" || strings.Contains(v, "://") {
				return fmt.Errorf("%s: expected local directory", field)
			}
			d.device = v
			if !filepath.IsAbs(v) {
				d.device = filepath.Join(dir, v)
			}
		case "o":
			for _, flag := range strings.Split(v, ",") {
				switch flag {
				case "bind":
					bind = true
				case "ro":
					d.readOnly = true
				case "rw":
				default:
					return fmt.Errorf("%s: unsupported option %q", field, flag)
				}
			}
		default:
			return fmt.Errorf("%s: unsupported", field)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(n.Content) > 0 && (!bind || d.device == "") {
		return fmt.Errorf("%s: local binds require device and o: bind", loc)
	}
	return nil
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
	var hasSource bool
	if item.Kind == yaml.MappingNode {
		err := mapping(item, loc, func(key string, n *yaml.Node) error {
			field := loc + "." + key
			var err error
			switch key {
			case "type":
				kind, err = value(n, field)
			case "source":
				hasSource = true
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
		v.Anonymous = kind == "volume" && !hasSource
		if kind != "bind" && kind != "volume" {
			return v, fmt.Errorf("%s.type: expected bind or volume", loc)
		}
	} else {
		raw, err := value(item, loc)
		if err != nil {
			return v, err
		}
		fields := strings.Split(raw, ":")
		switch len(fields) {
		case 1:
			v.Anonymous, v.Target = true, raw
		case 2, 3:
			v.Source, v.Target = fields[0], fields[1]
		default:
			return v, fmt.Errorf("%s: expected TARGET or SOURCE:TARGET[:ro|rw]", loc)
		}
		if len(fields) == 3 {
			if fields[2] != "rw" && fields[2] != "ro" {
				return v, fmt.Errorf("%s: expected ro or rw", loc)
			}
			v.ReadOnly = fields[2] == "ro"
		}
	}
	source := v.Source
	bind := filepath.IsAbs(source) || source == "." || source == ".." || strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../")
	if kind == "bind" && !bind || kind == "volume" && bind || !bind && !v.Anonymous && !namePattern.MatchString(source) {
		return v, fmt.Errorf("%s.source: expected a bind path or volume name matching the mount type", loc)
	}
	v.Named = !bind && !v.Anonymous
	v.Target = path.Clean(v.Target)
	if !path.IsAbs(v.Target) || v.Target == "/" || strings.Contains(v.Target, ",") {
		return v, fmt.Errorf("%s.target: expected absolute guest path other than /", loc)
	}
	return v, nil
}

func resolveVolumes(volumes []Volume, declared map[string]volumeDeclaration, dir, bindDir, name, project string) error {
	for i := range volumes {
		v := &volumes[i]
		switch {
		case v.Anonymous:
			continue
		case v.Named:
			decl, ok := declared[v.Source]
			if !ok {
				return fmt.Errorf("services.%s.volumes[%d]: undeclared volume %q", name, i, v.Source)
			}
			v.Labels = decl.labels
			if decl.device != "" {
				v.Named = false
				v.RequireExisting = true
				v.HostPath = decl.device
				v.ReadOnly = v.ReadOnly || decl.readOnly
				continue
			}
			v.RequireExisting = decl.external
			folder, storage := "volumes", v.Source
			if decl.name != "" {
				storage = decl.name
			} else if project != "" && !decl.external {
				folder += "-" + project
			}
			v.HostPath = filepath.Join(dir, ".go-compose", folder, storage)
		case filepath.IsAbs(v.Source):
			v.HostPath = v.Source
		default:
			v.HostPath = filepath.Join(bindDir, v.Source)
		}
	}
	return nil
}

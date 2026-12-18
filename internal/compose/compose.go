// Package compose validates the supported Compose subset without side effects.
package compose

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Service struct {
	Build                     *Build
	Profiles                  []string
	Entrypoint, Command       []string
	EnvFiles                  []EnvFile
	Project, User, PullPolicy string
	Health                    *Healthcheck
	Conditions                map[string]string
	Restart                   string
	MaxRetries                int
	Name, Image, Dir          string
	Env, UnsetEnv, Depends    []string
	Ports                     []Port
	Volumes                   []Volume
}
type Port struct{ Host, Guest int }

func (p Port) String() string { return fmt.Sprintf("%d:%d", p.Host, p.Guest) }

var namePattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$")

func mapping(n *yaml.Node, loc string, visit func(string, *yaml.Node) error) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: expected a mapping", loc)
	}
	seen := map[string]bool{}
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Tag != "!!str" || seen[k.Value] {
			return fmt.Errorf("%s: invalid or duplicate key %q", loc, k.Value)
		}
		seen[k.Value] = true
		if err := visit(k.Value, v); err != nil {
			return err
		}
	}
	return nil
}
func value(n *yaml.Node, loc string) (string, error) {
	if n.Tag != "!!str" || n.Kind != yaml.ScalarNode || strings.ContainsRune(n.Value, 0) {
		return "", fmt.Errorf("%s: expected a string", loc)
	}
	return n.Value, nil
}
func list(n *yaml.Node, loc string) ([]string, error) {
	if n.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s: expected a list", loc)
	}
	var out []string
	for _, item := range n.Content {
		v, err := value(item, loc)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) field(k string, n *yaml.Node) error {
	loc := "services." + s.Name + "." + k
	var err error
	switch k {
	case "image":
		s.Image, err = value(n, loc)
		if err == nil && (s.Image == "" || strings.ContainsAny(s.Image, " \t\r\n")) {
			return fmt.Errorf("%s: expected an image reference", loc)
		}
	case "working_dir":
		s.Dir, err = value(n, loc)
		if err == nil && !path.IsAbs(s.Dir) {
			return fmt.Errorf("%s: expected absolute guest path", loc)
		}
	case "command":
		s.Command, err = command(n, loc)
	case "entrypoint":
		s.Entrypoint, err = command(n, loc)
	case "user":
		s.User, err = parseUser(n, loc)
	case "pull_policy":
		s.PullPolicy, err = value(n, loc)
		if err == nil {
			switch s.PullPolicy {
			case "always", "never", "missing", "build":
			case "if_not_present":
				s.PullPolicy = "missing"
			default:
				return fmt.Errorf("%s: expected always, never, missing, if_not_present or build", loc)
			}
		}
	case "depends_on":
		return s.dependencies(n, loc)
	case "profiles":
		s.Profiles, err = list(n, loc)
		for _, profile := range s.Profiles {
			if !namePattern.MatchString(profile) {
				return fmt.Errorf("%s: invalid profile %q", loc, profile)
			}
		}
	case "restart":
		return s.restart(n, loc)
	case "healthcheck":
		s.Health, err = parseHealth(n, loc)
	case "env_file":
		s.EnvFiles, err = parseEnvFiles(n, loc)
	case "environment":
		if n.Kind == yaml.SequenceNode {
			s.Env, err = list(n, loc)
			for _, entry := range s.Env {
				key, _, _ := strings.Cut(entry, "=")
				if key == "" || strings.ContainsAny(key, " \t\r\n") {
					return fmt.Errorf("%s: invalid variable name", loc)
				}
			}
			return err
		}
		return mapping(n, loc, func(key string, item *yaml.Node) error {
			if key == "" || strings.ContainsAny(key, "=\x00") {
				return fmt.Errorf("%s: invalid variable name", loc)
			}
			if item.Tag == "!!null" {
				s.Env = append(s.Env, key)
				return nil
			}
			v, e := value(item, loc+"."+key)
			if e == nil {
				s.Env = append(s.Env, key+"="+v)
			}
			return e
		})
	case "volumes":
		s.Volumes, err = parseVolumes(n, loc)
	case "ports":
		vals, e := list(n, loc)
		if e != nil {
			return e
		}
		for _, v := range vals {
			a, b, ok := strings.Cut(strings.TrimPrefix(v, "127.0.0.1:"), ":")
			h, e1 := strconv.ParseUint(a, 10, 16)
			g, e2 := strconv.ParseUint(b, 10, 16)
			if !ok || e1 != nil || e2 != nil || h == 0 || g == 0 {
				return fmt.Errorf("%s: expected [127.0.0.1:]HOST:GUEST", loc)
			}
			s.Ports = append(s.Ports, Port{int(h), int(g)})
		}
	default:
		if !strings.HasPrefix(k, "x-") {
			return fmt.Errorf("%s: unsupported", loc)
		}
	}
	return err
}

func Parse(data []byte) ([]Service, []string, error) {
	return ParseAt(data, ".")
}

func ParseAt(data []byte, dir string) ([]Service, []string, error) {
	return Options{}.Parse(data, dir)
}
func (o Options) Parse(data []byte, dir string) ([]Service, []string, error) {
	return o.ParseFiles([][]byte{data}, dir)
}

// ParseFiles applies Compose overrides in order, resolving paths against the first file’s directory.
func (o Options) ParseFiles(files [][]byte, dir string) ([]Service, []string, error) {
	vars, profiles, err := o.load(dir)
	if err != nil {
		return nil, nil, err
	}
	declared := map[string]bool{}
	root, project, err := loadProject(files, vars)
	if err != nil {
		return nil, nil, err
	}
	var warnings []string
	pending := map[string]Service{}
	names := map[string]bool{}
	ports := map[int]string{}
	err = mapping(root, "project", func(k string, n *yaml.Node) error {
		switch {
		case k == "name":
			return nil
		case k == "version":
			warnings = append(warnings, "version is obsolete and ignored")
		case strings.HasPrefix(k, "x-"):
		case k == "volumes":
			return declarations(n, declared)
		case k == "services":
			return mapping(n, k, func(name string, node *yaml.Node) error {
				if !namePattern.MatchString(name) || strings.HasSuffix(name, ".") || names[strings.ToLower(name)] {
					return fmt.Errorf("services: invalid or conflicting name %q", name)
				}
				names[strings.ToLower(name)] = true
				s := Service{Name: name, Project: project, Restart: "no"}
				expand := func(key string, item *yaml.Node) error {
					if len(files) > 1 { // Already expanded before merging.
						return nil
					}
					return vars.expand(item, "services."+name+"."+key)
				}
				if err := mapping(node, "services."+name, func(key string, item *yaml.Node) error {
					if key == "profiles" {
						if err := expand(key, item); err != nil {
							return err
						}
						return s.field(key, item)
					}
					return nil
				}); err != nil {
					return err
				}
				if !enabled(s.Profiles, profiles) {
					return nil
				}
				if err := mapping(node, "services."+name, func(key string, item *yaml.Node) error {
					if key == "profiles" || strings.HasPrefix(key, "x-") {
						return nil
					}

					if err := expand(key, item); err != nil {
						return err
					}
					if key == "build" {
						b, err := parseBuild(item, dir, "services."+name+".build")
						s.Build = b
						return err
					}
					return s.field(key, item)
				}); err != nil {
					return err
				}
				if s.PullPolicy == "build" && s.Build == nil {
					return fmt.Errorf("services.%s.pull_policy: build requires a build context", name)
				}
				if s.Image == "" && s.Build == nil {
					return fmt.Errorf("services.%s.image: specify image or build", name)
				}
				for _, p := range s.Ports {
					if owner := ports[p.Host]; owner != "" {
						return fmt.Errorf("services.%s.ports: port %d already assigned to %s", name, p.Host, owner)
					}
					ports[p.Host] = name
				}
				if err := s.loadEnv(dir, vars); err != nil {
					return fmt.Errorf("services.%s.env_file: %w", name, err)
				}
				pending[name] = s
				return nil
			})
		default:
			return fmt.Errorf("%s: unsupported", k)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if len(pending) == 0 && len(names) > 0 {
		return nil, nil, fmt.Errorf("no active services: select a --profile")
	}
	if len(pending) == 0 {
		return nil, nil, fmt.Errorf("services: at least one service required")
	}
	for _, s := range pending {
		if err := resolveVolumes(s.Volumes, declared, dir, s.Name, project); err != nil {
			return nil, nil, err
		}
		for _, d := range s.Depends {
			if dep, ok := pending[d]; !ok {
				if names[strings.ToLower(d)] {
					return nil, nil, fmt.Errorf("services.%s.depends_on: %s disabled by profiles", s.Name, d)
				}
				return nil, nil, fmt.Errorf("services.%s.depends_on: unknown service %q", s.Name, d)
			} else if s.Conditions[d] == "service_healthy" && dep.Health == nil {
				return nil, nil, fmt.Errorf("services.%s.depends_on: %s needs a healthcheck", s.Name, d)
			}
		}
	}
	var plan []Service
	for len(pending) > 0 {
		var next string
		for name, s := range pending {
			if !slices.ContainsFunc(s.Depends, func(d string) bool { _, ok := pending[d]; return ok }) && (next == "" || name < next) {
				next = name
			}
		}
		if next == "" {
			return nil, nil, fmt.Errorf("services: dependency cycle")
		}
		plan = append(plan, pending[next])
		delete(pending, next)
	}
	return plan, warnings, nil
}

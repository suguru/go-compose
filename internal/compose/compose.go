// Package compose validates the supported Compose subset without side effects.
package compose

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"go.yaml.in/yaml/v3"
)

type Service struct {
	Build                     *Build
	Ulimits                   []Ulimit
	ShmSize                   int64 // /dev/shm capacity in bytes, zero keeps the guest default.
	Profiles                  []string
	Entrypoint, Command       []string
	EnvFiles                  []EnvFile
	Project, User, PullPolicy string
	Health                    *Healthcheck
	Conditions                map[string]string
	Restart                   string
	MaxRetries                int
	Name, Image, Dir          string
	ContainerName             string
	Env, UnsetEnv, Depends    []string
	Ports                     []Port
	Volumes                   []Volume
}
type Port struct{ Host, Guest int }

func (p Port) String() string { return fmt.Sprintf("%d:%d", p.Host, p.Guest) }

var namePattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$")

func validNetworkName(name string) bool {
	return namePattern.MatchString(name) && !strings.HasSuffix(name, ".")
}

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
	case "container_name":
		s.ContainerName, err = value(n, loc)
		if err == nil && !validNetworkName(s.ContainerName) {
			return fmt.Errorf("%s: expected 1-63 letters, digits, dots, underscores or hyphens, starting with a letter or digit and not ending in a dot", loc)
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
	case "shm_size":
		var size types.UnitBytes
		if (n.Tag != "!!int" && n.Tag != "!!str") || size.DecodeMapstructure(n.Value) != nil || size <= 0 {
			return fmt.Errorf("%s: expected a positive byte count or size such as 256m", loc)
		}
		s.ShmSize = int64(size)
	case "ulimits":
		s.Ulimits, err = parseUlimits(n, loc)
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
	root, project, err := loadProject(files, vars)
	if err != nil {
		return nil, nil, err
	}
	p := planBuilder{
		project:  project,
		profiles: profiles,
		pending:  map[string]Service{},
		names:    map[string]bool{},
		declared: map[string]volumeDeclaration{},
		ports:    map[int]string{},
		dirs:     map[string]string{},
		active:   map[string]bool{},
	}
	src := projectSource{dir: dir, vars: vars, merged: len(files) > 1}
	if err := p.collect(root, src); err != nil {
		return nil, nil, err
	}
	return p.plan(dir)
}

// Assemble all local resources before checking references and startup order.
type planBuilder struct {
	project            string
	profiles, warnings []string
	pending            map[string]Service
	names              map[string]bool
	declared           map[string]volumeDeclaration
	ports              map[int]string
	dirs               map[string]string
	active             map[string]bool // canonical file paths on the current include chain
}

func (p *planBuilder) collect(root *yaml.Node, src projectSource) error {
	if err := p.includes(root, src); err != nil {
		return err
	}
	return mapping(root, "project", func(k string, n *yaml.Node) error {
		switch {
		case k == "name" || k == "include":
			return nil
		case k == "version":
			p.warnings = append(p.warnings, "version is obsolete and ignored")
		case strings.HasPrefix(k, "x-"):
		case k == "volumes":
			if !src.merged {
				if err := src.vars.expand(n, k); err != nil {
					return err
				}
			}
			return declarations(n, p.declared, src.dir)
		case k == "services":
			return mapping(n, k, func(name string, node *yaml.Node) error {
				return p.addService(name, node, src)
			})
		default:
			return fmt.Errorf("%s: unsupported", k)
		}
		return nil
	})
}

func (p *planBuilder) addService(name string, node *yaml.Node, src projectSource) error {
	if p.names[strings.ToLower(name)] {
		return fmt.Errorf("services.%s: conflicting service name across Compose files", name)
	}
	if !validNetworkName(name) {
		return fmt.Errorf("services: invalid or conflicting name %q", name)
	}
	p.names[strings.ToLower(name)] = true
	s := Service{Name: name, Project: p.project, Restart: "no"}
	expand := func(key string, item *yaml.Node) error {
		if src.merged { // Already expanded before merging.
			return nil
		}
		return src.vars.expand(item, "services."+name+"."+key)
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
	if !enabled(s.Profiles, p.profiles) {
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
			b, err := parseBuild(item, src.dir, "services."+name+".build")
			s.Build = b
			return err
		}
		return s.field(key, item)
	}); err != nil {
		return err
	}
	if s.ShmSize > 0 {
		for i, v := range s.Volumes {
			if v.Target == "/dev" || v.Target == "/dev/shm" || strings.HasPrefix(v.Target, "/dev/shm/") {
				return fmt.Errorf("services.%s.shm_size: conflicts with volumes[%d] at %s", name, i, v.Target)
			}
		}
	}
	if s.PullPolicy == "build" && s.Build == nil {
		return fmt.Errorf("services.%s.pull_policy: build requires a build context", name)
	}
	if s.Image == "" && s.Build == nil {
		return fmt.Errorf("services.%s.image: specify image or build", name)
	}
	for _, port := range s.Ports {
		if owner := p.ports[port.Host]; owner != "" {
			return fmt.Errorf("services.%s.ports: port %d already assigned to %s", name, port.Host, owner)
		}
		p.ports[port.Host] = name
	}
	if err := s.loadEnv(src.dir, src.vars); err != nil {
		return fmt.Errorf("services.%s.env_file: %w", name, err)
	}
	p.pending[name] = s
	p.dirs[name] = src.dir
	return nil
}

func (p *planBuilder) plan(dir string) ([]Service, []string, error) {
	pending := p.pending
	if len(pending) == 0 && len(p.names) > 0 {
		return nil, nil, fmt.Errorf("no active services: select a --profile")
	}
	if len(pending) == 0 {
		return nil, nil, fmt.Errorf("services: at least one service required")
	}
	// Reserve active service names first so an explicit name cannot hide a peer's DNS alias.
	owners := map[string]string{}
	for name := range pending {
		owners[strings.ToLower(name)] = name
	}
	for _, s := range pending {
		if s.ContainerName != "" {
			key := strings.ToLower(s.ContainerName)
			if owner := owners[key]; owner != "" && owner != s.Name {
				return nil, nil, fmt.Errorf("services.%s.container_name: %q conflicts with service %s", s.Name, s.ContainerName, owner)
			}
			owners[key] = s.Name
		}
		if err := resolveVolumes(s.Volumes, p.declared, dir, p.dirs[s.Name], s.Name, p.project); err != nil {
			return nil, nil, err
		}
		for _, d := range s.Depends {
			if dep, ok := pending[d]; !ok {
				if p.names[strings.ToLower(d)] {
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
	return plan, p.warnings, nil
}

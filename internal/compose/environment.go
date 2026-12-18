package compose

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/dotenv"
	"github.com/compose-spec/compose-go/v2/template"
	"go.yaml.in/yaml/v3"
)

type Options struct {
	EnvFiles, Profiles []string
}

type variables map[string]string

func (v variables) lookup(key string) (string, bool) {
	if val, ok := os.LookupEnv(key); ok && (key != "COMPOSE_PROJECT_NAME" || val != "") {
		return val, true
	}
	val, ok := v[key]
	return val, ok
}
func (v variables) read(file string, optional bool) error {
	data, err := os.ReadFile(file)
	if optional && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	vals, err := dotenv.UnmarshalBytesWithLookup(data, v.lookup)
	if err != nil {
		return fmt.Errorf("%s: invalid dotenv file", file)
	}
	for k, val := range vals {
		v[k] = val
	}
	return nil
}
func (o Options) load(dir string) (variables, []string, error) {
	v := variables{}
	if len(o.EnvFiles) == 0 {
		if err := v.read(filepath.Join(dir, ".env"), true); err != nil {
			return nil, nil, err
		}
	}
	for _, file := range o.EnvFiles {
		if err := v.read(file, false); err != nil {
			return nil, nil, err
		}
	}
	profiles := o.Profiles
	if len(profiles) == 0 {
		if names, ok := v.lookup("COMPOSE_PROFILES"); ok {
			for _, name := range strings.Split(names, ",") {
				if p := strings.TrimSpace(name); p != "" {
					profiles = append(profiles, p)
				}
			}
		}
	}
	return v, profiles, nil
}

// Expand values after YAML decoding so substituted text cannot add YAML fields.
func (v variables) expand(n *yaml.Node, loc string) error {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" && strings.Contains(n.Value, "$") {
		val, err := template.SubstituteWithOptions(n.Value, v.lookup, template.WithoutLogging)
		if err != nil {
			return fmt.Errorf("%s: interpolation failed: %w", loc, err)
		}
		n.Value = val
	}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			continue
		}
		if err := v.expand(c, loc); err != nil {
			return err
		}
	}
	return nil
}

func enabled(profiles, active []string) bool {
	return len(profiles) == 0 || slices.Contains(active, "*") || slices.ContainsFunc(profiles, func(p string) bool { return slices.Contains(active, p) })
}

func (s *Service) loadEnv(dir string, project variables) error {
	if len(s.EnvFiles) == 0 && len(s.Env) == 0 {
		return nil
	}
	values := variables{}
	for _, spec := range s.EnvFiles {
		file := spec.Path
		if !filepath.IsAbs(file) {
			file = filepath.Join(dir, file)
		}
		data, err := os.ReadFile(file)
		if !spec.Required && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		lookup := func(k string) (string, bool) {
			if val, ok := values[k]; ok {
				return val, true
			}
			return project.lookup(k)
		}
		if spec.Raw {
			if err := readRaw(data, values, lookup); err != nil {
				return fmt.Errorf("invalid raw env file %s", file)
			}
			continue
		}
		vals, err := dotenv.UnmarshalBytesWithLookup(data, lookup)
		if err != nil {
			return fmt.Errorf("invalid dotenv file %s", file)
		}
		for k, v := range vals {
			values[k] = v
		}
	}
	unset := map[string]bool{}
	for _, entry := range s.Env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			v, ok = project.lookup(k)
		}
		if ok {
			delete(unset, k)
			values[k] = v
		} else {
			unset[k] = true
			delete(values, k)
		}
	}
	for key := range unset {
		s.UnsetEnv = append(s.UnsetEnv, key)
	}
	slices.Sort(s.UnsetEnv)
	s.Env = nil
	for k, v := range values {
		s.Env = append(s.Env, k+"="+v)
	}
	slices.Sort(s.Env)
	return nil
}

type EnvFile struct {
	Path          string
	Required, Raw bool
}

func parseEnvFiles(n *yaml.Node, loc string) ([]EnvFile, error) {
	items := []*yaml.Node{n}
	if n.Kind == yaml.SequenceNode {
		items = n.Content
	}
	var result []EnvFile
	for i, item := range items {
		field := fmt.Sprintf("%s[%d]", loc, i)
		file := EnvFile{Required: true}
		var err error
		if item.Kind == yaml.ScalarNode {
			file.Path, err = value(item, field)
		} else {
			err = mapping(item, field, func(key string, v *yaml.Node) error {
				switch key {
				case "path":
					path, err := value(v, field+".path")
					file.Path = path
					return err
				case "required":
					if v.Tag != "!!bool" {
						return fmt.Errorf("%s.required: expected a boolean", field)
					}
					return v.Decode(&file.Required)
				case "format":
					if v.Tag != "!!str" || v.Value != "raw" {
						return fmt.Errorf("%s.format: only raw is supported", field)
					}
					file.Raw = true
				default:
					return fmt.Errorf("%s.%s: unsupported", field, key)
				}
				return nil
			})
		}
		if err != nil {
			return nil, err
		}
		if file.Path == "" {
			return nil, fmt.Errorf("%s.path: expected a file", field)
		}
		result = append(result, file)
	}
	return result, nil
}

func readRaw(data []byte, values variables, lookup func(string) (string, bool)) error {
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimLeft(strings.TrimSuffix(line, "\r"), " \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if k == "" || strings.ContainsAny(k, " \t\x00") || strings.ContainsRune(v, 0) {
			return fmt.Errorf("invalid raw entry")
		}
		if !ok {
			v, ok = lookup(k)
		}
		if ok {
			values[k] = v
		}
	}
	return nil
}

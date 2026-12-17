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
	if val, ok := os.LookupEnv(key); ok {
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
	if len(s.EnvFiles) == 0 {
		return nil
	}
	values := variables{}
	for _, file := range s.EnvFiles {
		if !filepath.IsAbs(file) {
			file = filepath.Join(dir, file)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		vals, err := dotenv.UnmarshalBytesWithLookup(data, func(k string) (string, bool) {
			if val, ok := values[k]; ok {
				return val, true
			}
			return project.lookup(k)
		})
		if err != nil {
			return fmt.Errorf("invalid dotenv file %s", file)
		}
		for k, v := range vals {
			values[k] = v
		}
	}
	for _, entry := range s.Env {
		k, v, _ := strings.Cut(entry, "=")
		values[k] = v
	}
	s.Env = nil
	for k, v := range values {
		s.Env = append(s.Env, k+"="+v)
	}
	slices.Sort(s.Env)
	return nil
}

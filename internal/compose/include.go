package compose

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

type projectSource struct {
	dir    string
	vars   variables
	merged bool
}

type include struct {
	paths, envFiles []string
	dir             string
}

func includePath(dir, path, loc string) (string, error) {
	if strings.TrimSpace(path) == "" || strings.Contains(path, "://") || strings.HasPrefix(path, "git@") {
		return "", fmt.Errorf("%s: expected a local path", loc)
	}
	if filepath.IsAbs(path) {
		return path, nil
	}
	return filepath.Join(dir, path), nil
}

func includePaths(n *yaml.Node, dir, loc string) ([]string, error) {
	items := n.Content
	if n.Kind != yaml.SequenceNode {
		items = []*yaml.Node{n}
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%s: expected at least one path", loc)
	}
	var paths []string
	for _, item := range items {
		raw, err := value(item, loc)
		if err != nil {
			return nil, err
		}
		path, err := includePath(dir, raw, loc)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func parseInclude(n *yaml.Node, dir, loc string) (include, error) {
	var inc include
	var err error
	if n.Kind == yaml.ScalarNode {
		inc.paths, err = includePaths(n, dir, loc)
	} else {
		err = mapping(n, loc, func(key string, item *yaml.Node) error {
			field := loc + "." + key
			var e error
			switch key {
			case "path":
				inc.paths, e = includePaths(item, dir, field)
			case "env_file":
				inc.envFiles, e = includePaths(item, dir, field)
			case "project_directory":
				raw, err := value(item, field)
				if err != nil {
					return err
				}
				inc.dir, e = includePath(dir, raw, field)
			default:
				return fmt.Errorf("%s: unsupported", field)
			}
			return e
		})
	}
	if err != nil {
		return inc, err
	}
	if len(inc.paths) == 0 {
		return inc, fmt.Errorf("%s.path: required", loc)
	}
	if inc.dir == "" {
		inc.dir = filepath.Dir(inc.paths[0])
	}
	return inc, nil
}

func (p *planBuilder) includes(root *yaml.Node, src projectSource) error {
	return mapping(root, "project", func(key string, n *yaml.Node) error {
		if key != "include" {
			return nil
		}
		if n.Kind != yaml.SequenceNode {
			return fmt.Errorf("include: expected a list")
		}
		for i, item := range n.Content {
			loc := fmt.Sprintf("include[%d]", i)
			if err := src.vars.expand(item, loc); err != nil {
				return err
			}
			inc, err := parseInclude(item, src.dir, loc)
			if err != nil {
				return err
			}
			if err := p.importProject(inc, src.vars); err != nil {
				return fmt.Errorf("%s (%s): %w", loc, inc.paths[0], err)
			}
		}
		return nil
	})
}

func (p *planBuilder) importProject(inc include, parent variables) error {
	var files [][]byte
	for _, path := range inc.paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		canonical, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return err
		}
		if p.active[canonical] {
			return fmt.Errorf("include cycle through %s", path)
		}
		p.active[canonical] = true
		defer delete(p.active, canonical)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files = append(files, data)
	}

	// Defaults stay local to the included project. Parent values also take
	// precedence while interpolating subsequent dotenv files.
	vars := maps.Clone(parent)
	if len(inc.envFiles) == 0 {
		if err := vars.read(filepath.Join(inc.dir, ".env"), true); err != nil {
			return err
		}
		maps.Copy(vars, parent)
	}
	for _, file := range inc.envFiles {
		if err := vars.read(file, false); err != nil {
			return err
		}
		maps.Copy(vars, parent)
	}
	root, _, err := loadProject(files, vars)
	if err != nil {
		return err
	}
	return p.collect(root, projectSource{dir: inc.dir, vars: vars, merged: len(files) > 1})
}

package compose

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/override"
	"go.yaml.in/yaml/v3"
)

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Decode each document separately so anchors stay file-local. Let the YAML
// decoder handle alias limits, cycles and merge-key precedence.
func document(data []byte, changes *[]directive) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("compose file: %w", err)
	}
	if dec.Decode(new(yaml.Node)) != io.EOF {
		return nil, fmt.Errorf("expected one YAML document")
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("project: expected a mapping")
	}
	aliases, err := inspectYAML(root, nil, changes)
	if err != nil {
		return nil, err
	}
	if aliases {
		var model map[string]any
		if err := root.Decode(&model); err != nil {
			return nil, fmt.Errorf("invalid or duplicate YAML key or alias: %w", err)
		}
		if err := root.Encode(model); err != nil {
			return nil, err
		}
	}
	return root, nil
}

func loadProject(files [][]byte, vars variables) (*yaml.Node, string, error) {
	if len(files) == 0 {
		return nil, "", fmt.Errorf("no Compose file")
	}
	var docs []*yaml.Node
	changes := make([][]directive, len(files))
	var project string
	for i, data := range files {
		root, err := document(data, &changes[i])
		if err != nil {
			return nil, "", fmt.Errorf("file %d: %w", i+1, err)
		}
		err = mapping(root, "project", func(key string, item *yaml.Node) error {
			if key != "name" {
				return nil
			}
			if err := vars.expand(item, "name"); err != nil {
				return err
			}
			name, err := value(item, "name")
			if err != nil || !projectName.MatchString(name) {
				return fmt.Errorf("name: expected a lowercase project name starting with a letter or digit")
			}
			project = name
			return nil
		})
		if err != nil {
			return nil, "", err
		}
		docs = append(docs, root)
	}
	if name, ok := vars.lookup("COMPOSE_PROJECT_NAME"); ok && name != "" {
		if !projectName.MatchString(name) {
			return nil, "", fmt.Errorf("invalid COMPOSE_PROJECT_NAME")
		}
		project = name
	}
	if project != "" {
		vars["COMPOSE_PROJECT_NAME"] = project
	}
	if len(changes[0]) != 0 {
		return nil, "", fmt.Errorf("!override and !reset require an override file")
	}
	if len(docs) == 1 {
		return docs[0], project, nil
	}

	// Interpolate before merging so resource keys such as mount targets match
	// their expanded values. Do not expand escaped dollars a second time.
	merged := map[string]any{}
	for i, doc := range docs {
		if err := mapping(doc, "project", func(key string, n *yaml.Node) error {
			if key == "volumes" {
				return vars.expand(n, key)
			}
			if key != "services" {
				return nil
			}
			return mapping(n, key, func(name string, svc *yaml.Node) error {
				return mapping(svc, "services."+name, func(field string, v *yaml.Node) error {
					if strings.HasPrefix(field, "x-") {
						return nil
					}
					loc := "services." + name + "." + field
					return vars.expand(v, loc)
				})
			})
		}); err != nil {
			return nil, "", err
		}
		var model map[string]any
		if err := doc.Decode(&model); err != nil {
			return nil, "", fmt.Errorf("file %d: %w", i+1, err)
		}
		for _, change := range changes[i] {
			change.remove(merged)
			if change.reset {
				change.remove(model)
			}
		}
		services, _ := model["services"].(map[string]any)
		for name, service := range services {
			svc, _ := service.(map[string]any)
			if build, ok := svc["build"]; ok {
				switch build.(type) {
				case string, map[string]any:
				default:
					return nil, "", fmt.Errorf("services.%s.build: expected a context or mapping", name)
				}
			}
			if file, ok := svc["env_file"].(map[string]any); ok {
				svc["env_file"] = []any{file}
			}
		}
		var err error
		merged, err = override.Merge(merged, model)
		if err != nil {
			return nil, "", fmt.Errorf("file %d: %w", i+1, err)
		}
	}
	merged, err := override.EnforceUnicity(merged)
	if err != nil {
		return nil, "", err
	}
	var root yaml.Node
	if err := root.Encode(merged); err != nil {
		return nil, "", err
	}
	return &root, project, nil
}

// Compose merge directives operate on mapping entries. Removing the entry
// from the base makes !override replace it. !reset discards both values.
type directive struct {
	path  []string
	reset bool
}

func (d directive) remove(m map[string]any) {
	for _, key := range d.path[:len(d.path)-1] {
		m, _ = m[key].(map[string]any)
	}
	delete(m, d.path[len(d.path)-1])
}

func inspectYAML(n *yaml.Node, path []string, changes *[]directive) (bool, error) {
	if n.Tag == "!reset" || n.Tag == "!override" {
		if len(path) < 3 || path[0] != "services" || slices.Contains(path, "") {
			return false, fmt.Errorf("%s: %s requires a service field", strings.Join(path, "."), n.Tag)
		}
		*changes = append(*changes, directive{slices.Clone(path), n.Tag == "!reset"})
		n.Tag = ""
		n.Tag = n.ShortTag()
	} else if strings.HasPrefix(n.Tag, "!") && !strings.HasPrefix(n.Tag, "!!") {
		return false, fmt.Errorf("%s: unsupported YAML tag %s", strings.Join(path, "."), n.Tag)
	}
	aliases := n.Kind == yaml.AliasNode
	for i := 0; i < len(n.Content); i++ {
		key := ""
		if n.Kind == yaml.MappingNode {
			k := n.Content[i]
			if k.Tag == "!!merge" {
				aliases = true
			} else if k.Tag != "!!str" {
				return false, fmt.Errorf("%s: invalid key %q", strings.Join(path, "."), k.Value)
			}
			key = k.Value
			i++
		}
		found, err := inspectYAML(n.Content[i], append(path, key), changes)
		if err != nil {
			return false, err
		}
		aliases = aliases || found
	}
	return aliases, nil
}

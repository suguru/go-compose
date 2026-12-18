package runner

import (
	"bytes"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/moby/buildkit/frontend/dockerfile/instructions"
	"github.com/moby/buildkit/frontend/dockerfile/linter"
	"github.com/moby/buildkit/frontend/dockerfile/parser"
)

// A nil selection means the entire subtree. An empty selection needs no files.
type buildInputs map[string]buildInputs

func dockerfileInputs(recipe []byte) buildInputs {
	parsed, err := parser.Parse(bytes.NewReader(recipe))
	if err != nil {
		return nil
	}
	inputs := buildInputs{}
	lint := linter.New(&linter.Config{})
	for _, node := range parsed.AST.Children {
		switch strings.ToUpper(node.Value) {
		case "ONBUILD":
			return nil
		case "RUN":
			for _, flag := range node.Flags {
				if !strings.HasPrefix(flag, "--network=") {
					return nil
				}
			}
			continue
		case "COPY", "ADD":
		default:
			continue
		}
		cmd, err := instructions.ParseInstructionWithLinter(node, lint)
		if err != nil {
			return nil
		}
		var sources []string
		switch c := cmd.(type) {
		case *instructions.CopyCommand:
			if c.From != "" {
				continue
			}
			sources = c.SourcePaths
		case *instructions.AddCommand:
			sources = c.SourcePaths
		default:
			return nil
		}
		for _, src := range sources {
			// Leave variable expansion, complex globbing and non-local
			// paths to the builder with the complete context.
			if strings.ContainsAny(src, "$\\\"'`{}[]") || strings.Contains(src, "**") || strings.Contains(src, "://") {
				return nil
			}
			src = path.Clean(src)
			if src == "." || !fs.ValidPath(src) {
				return nil
			}
			inputs.add(src)
		}
	}
	return inputs
}

func (in buildInputs) add(src string) {
	head, tail, more := strings.Cut(src, "/")
	// A directory glob selects the entire matching subtrees.
	if !more || strings.ContainsAny(head, "*?") {
		in[head] = nil
		return
	}
	child, ok := in[head]
	if !ok {
		child = buildInputs{}
		in[head] = child
	}
	if child != nil {
		child.add(tail)
	}
}

func (in buildInputs) matchesGlob(name string) bool {
	for pattern := range in {
		if strings.ContainsAny(pattern, "*?") {
			if matched, _ := path.Match(pattern, name); matched {
				return true
			}
		}
	}
	return false
}

// Keep WalkDir's symlink and ignore handling, but never enumerate siblings
// of a literal source, even when a parent has millions of entries.
type inputFS struct {
	fs.FS
	inputs buildInputs
}

func (s inputFS) ReadDir(dir string) ([]fs.DirEntry, error) {
	in := s.inputs
	if dir != "." {
		for _, part := range strings.Split(dir, "/") {
			// A matching glob selects the whole subtree, even if a
			// second source also names a specific file inside it.
			if in == nil || in.matchesGlob(part) {
				return fs.ReadDir(s.FS, dir)
			}
			in = in[part]
		}
	}
	if in == nil {
		return fs.ReadDir(s.FS, dir)
	}
	for name := range in {
		if strings.ContainsAny(name, "*?") {
			entries, err := fs.ReadDir(s.FS, dir)
			if err != nil {
				return nil, err
			}
			return slices.DeleteFunc(entries, func(e fs.DirEntry) bool {
				_, literal := in[e.Name()]
				return !literal && !in.matchesGlob(e.Name())
			}), nil
		}
	}
	entries := make([]fs.DirEntry, 0, len(in))
	for _, name := range slices.Sorted(maps.Keys(in)) {
		info, err := fs.Lstat(s.FS, path.Join(dir, name))
		// The builder reports missing inputs only for active stages.
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		entries = append(entries, fs.FileInfoToDirEntry(info))
	}
	return entries, nil
}

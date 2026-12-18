package runner

import (
	"slices"
	"testing"

	linux "github.com/goccy/go-linux"
	"github.com/suguru/go-compose/internal/compose"
)

func TestProgram(t *testing.T) {
	image := linux.ImageConfig{Entrypoint: []string{"start"}, Cmd: []string{"default"}}
	for _, tc := range []struct {
		fields string
		want   []string
	}{
		{"", []string{"start", "default"}},
		{", command: null, entrypoint: null", []string{"start", "default"}},
		{", command: 'a \"b c\"'", []string{"start", "a", "b c"}},
		{", command: []", []string{"start"}},
		{", entrypoint: override", []string{"override"}},
		{", entrypoint: [], command: [demo]", []string{"demo"}},
		{", entrypoint: ''", nil},
	} {
		plan, _, err := compose.Parse([]byte("services: {app: {image: demo" + tc.fields + "}}"))
		if err != nil {
			t.Fatal(err)
		}
		if got := program(plan[0], image); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.fields, got, tc.want)
		}
	}
}

type imageWithEnv struct {
	linux.OCIImage
	env []string
}

func (img imageWithEnv) Config() linux.ImageConfig { return linux.ImageConfig{Env: img.env} }

func TestUnsetDoesNotMutateSharedImage(t *testing.T) {
	base := imageWithEnv{env: []string{"A=base", "B=other"}}
	image := serviceImage{base, []string{"A"}}
	if !slices.Equal(image.Config().Env, []string{"B=other"}) || base.env[0] != "A=base" {
		t.Fatal(image.Config().Env, base.env)
	}
}

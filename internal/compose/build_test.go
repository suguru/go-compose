package compose

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBuild(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BUILD_INPUT", "src")
	for _, tc := range []struct{ fields, context, target, arg string }{
		{"build: ./app", "app", "", ""},
		{"image: demo, build: {context: '${BUILD_INPUT}', dockerfile: Dockerfile, target: app, args: {KEY: '${BUILD_INPUT}'}}", "src", "app", "src"},
		{"build: {args: ['KEY=a=b']}", ".", "", "a=b"},
	} {
		plan, _, err := ParseAt([]byte("services: {api: {"+tc.fields+"}}"), dir)
		if err != nil {
			t.Fatal(err)
		}
		b := plan[0].Build
		if b == nil || b.Context != filepath.Join(dir, tc.context) || b.Target != tc.target || b.Args["KEY"] != tc.arg {
			t.Errorf("%s: %+v", tc.fields, b)
		}
	}
}

func TestRejectInvalidBuild(t *testing.T) {
	for input, field := range map[string]string{
		"''": "context", "https://example.com/repo": "context",
		"{context: []}": "context", "{dockerfile: ../other}": "dockerfile",
		"{dockerfile: /other}": "dockerfile", "{dockerfile: ''}": "dockerfile",
		"{dockerfile: []}": "dockerfile", "{dockerfile: .}": "dockerfile",
		"{no_cache: 'true'}": "no_cache",
		"{network: host}":    "network", "{network: true}": "network",
		"{target: true}": "target", "{args: [KEY]}": "args",
		"{args: [K=a,K=b]}": "args", "{args: {K: null}}": "args.K",
	} {
		_, _, err := Parse([]byte("services: {api: {build: " + input + "}}"))
		if err == nil || !strings.Contains(err.Error(), "services.api.build."+field) {
			t.Errorf("%s: %v", input, err)
		}
	}
}

func TestBuildNetwork(t *testing.T) {
	for _, mode := range []string{"none", "default"} {
		t.Setenv("BUILD_NETWORK", mode)
		plan, _, err := Parse([]byte("services: {app: {build: {network: '${BUILD_NETWORK}', no_cache: true}}}"))
		if err != nil {
			t.Fatal(err)
		}
		if !plan[0].Build.NoCache {
			t.Fatal("expected no_cache")
		}
		if got := plan[0].Build.Network; got != mode {
			t.Fatalf("got network %q, want %q", got, mode)
		}
	}
}

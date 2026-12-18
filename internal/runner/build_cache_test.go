package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-linux/oci"
	"github.com/suguru/go-compose/internal/compose"
)

func TestBuildCache(t *testing.T) {
	dir := t.TempDir()
	opts := oci.Options{CacheDir: t.TempDir()}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const recipe = "FROM scratch as app\nARG MSG\nENV MESSAGE=$MSG\nCOPY input /input\nCMD [\"/demo\"]\n"
	write("Custom", recipe)
	write("input", "hello")
	b := &compose.Build{Context: dir, Dockerfile: "Custom", Args: map[string]string{"MSG": "one"}}
	s := compose.Service{Name: "demo", Build: b}
	run := func(p PullPolicy, hit bool) {
		t.Helper()
		rec := new(pullRecorder)
		img, err := p.buildImage(t.Context(), s, rec, opts)
		if err != nil {
			t.Fatal(err)
		}
		defer img.Close()
		log := rec.log.String()
		if strings.Contains(log, "Using cached build image") != hit || strings.Contains(log, "Preparing build context") == hit {
			t.Fatalf("expected hit=%v, log %s", hit, log)
		}
		if env := strings.Join(img.Config().Env, " "); !strings.Contains(env, "MESSAGE="+b.Args["MSG"]) {
			t.Fatal(env)
		}
	}
	run(PullMissing, false)
	write("unrelated", "ignored")
	run(PullNever, true)
	run(PullAlways, false)
	run(PullMissing, true)
	b.NoCache = true
	run(PullMissing, false)
	b.NoCache = false
	s.PullPolicy = "build"
	run(PullMissing, false)
	s.PullPolicy = ""
	b.Args["MSG"] = "two"
	run(PullMissing, false)
	b.Target = "app"
	run(PullMissing, false)
	write("input", "world")
	run(PullMissing, false)
	if err := os.Chmod(filepath.Join(dir, "input"), 0700); err != nil {
		t.Fatal(err)
	}
	run(PullMissing, false)
	write("Custom", recipe+"# changed\n")
	run(PullMissing, false)
	write(".dockerignore", "other\n")
	run(PullMissing, false)
	b.Network = "none"
	run(PullMissing, false)
	run(PullMissing, true)
	images, err := oci.List(opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, img := range images {
		if err := oci.Remove(img.ID, opts); err != nil {
			t.Fatal(err)
		}
	}
	run(PullMissing, false)
	run(PullMissing, true)
}

func TestRootBuildCacheIgnoresExcludedFiles(t *testing.T) {
	dir := t.TempDir()
	opts := oci.Options{CacheDir: t.TempDir()}
	for name, data := range map[string]string{
		"Dockerfile":    "FROM scratch\nCOPY . /app/\nCMD [\"/demo\"]\n",
		".dockerignore": "ignored\n", "input": "hello",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 2 {
		if i == 1 {
			if err := os.WriteFile(filepath.Join(dir, "ignored"), []byte("x"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		rec := new(pullRecorder)
		img, err := PullNever.buildImage(t.Context(), compose.Service{Name: "app", Build: &compose.Build{Context: dir}}, rec, opts)
		if err != nil {
			t.Fatal(err)
		}
		img.Close()
		if strings.Contains(rec.log.String(), "Using cached build image") != (i == 1) {
			t.Fatal(rec.log.String())
		}
	}
}

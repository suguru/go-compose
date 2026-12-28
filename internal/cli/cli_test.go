package cli

import (
	"os"
	"testing"
)

func TestCLI(t *testing.T) {
	file := "../../testdata/smoke/compose.yaml"
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"config", "-f", file}, 0},
		{[]string{"config", "-f", "../../testdata/build/compose.yaml"}, 0},
		{[]string{"build", "-f", file, "--pull", "never"}, 0},
		{[]string{"build", "-f", file, "--tui"}, 2},
		{[]string{"build", "-f", file, "--no-cache"}, 0},
		{[]string{"config", "-f", file, "--no-cache"}, 2},
		{[]string{"config", "-f", file, "--allow-private-host", "github.com"}, 2},
		{[]string{"build", "-f", file, "--allow-private-host", ""}, 2},
		{[]string{"build", "-f", file, "--allow-private-host", "github.com", "--allow-private-host", "example.com"}, 0},
		{[]string{"-f", file, "config", "--tui"}, 2},
		{[]string{"-f", file, "-f", file, "config"}, 0},
		{[]string{"up", "-d"}, 2},
		{[]string{"unknown"}, 2},
		{[]string{"--help"}, 0},
		{nil, 0},
		{[]string{"-f", "missing.yaml"}, 0},
		{[]string{"config", "--no-tui", "-f", file}, 2},
		{[]string{"up", "--tui", "--no-tui"}, 2},
		{[]string{"up", "--pull", "sometimes"}, 2},
		{[]string{"config", "-f", file, "--pull", "always"}, 2},
	} {
		if n := Run(tc.args); n != tc.want {
			t.Errorf("%v: %d", tc.args, n)
		}
	}
}

func TestComposeFileFallback(t *testing.T) {
	t.Chdir(t.TempDir())
	if Run([]string{"config"}) != 2 {
		t.Fatal("expected missing file error")
	}
	for _, name := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"} {
		if err := os.WriteFile(name, []byte("services: {web: {image: busybox}} # "+name), 0600); err != nil {
			t.Fatal(err)
		}
		data, err := readComposeFile("", false)
		if err != nil || string(data) != "services: {web: {image: busybox}} # "+name {
			t.Fatalf("expected %s, got %s (%v)", name, data, err)
		}
		if Run([]string{"config"}) != 0 {
			t.Fatalf("could not load %s", name)
		}
	}
	if err := os.WriteFile("compose.yaml", []byte("invalid: true"), 0600); err != nil {
		t.Fatal(err)
	}
	if Run([]string{"config"}) != 2 {
		t.Fatal("invalid primary file should fail")
	}
	if Run([]string{"config", "-f", "docker-compose.yml"}) != 0 {
		t.Fatal("explicit file should win")
	}
	if Run([]string{"config", "-f", "missing.yaml"}) != 2 {
		t.Fatal("missing explicit file should fail")
	}
}

func TestUpDefaultsToTUI(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("compose.yaml", []byte("services: {web: {image: invalid.invalid/test:offline, volumes: ['./output:/output']}}"), 0600); err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	old := os.Stdin
	os.Stdin = input
	defer func() { os.Stdin = old }()
	// A noninteractive terminal must fail before the runner creates mounts.
	for _, args := range [][]string{{"up", "--pull", "never"}, {"-f", "compose.yaml", "up", "--tui", "--pull", "never"}} {
		if code := Run(args); code != 1 {
			t.Fatalf("%v: expected non-terminal error, got %d", args, code)
		}
	}
	if _, err := os.Stat("output"); !os.IsNotExist(err) {
		t.Fatal("unexpected console startup")
	}
	if code := Run([]string{"up", "--no-tui", "--pull", "never"}); code != 1 {
		t.Fatalf("expected cache miss, got %d", code)
	}
	if _, err := os.Stat("output"); err != nil {
		t.Fatal("console runner did not prepare mounts", err)
	}
}

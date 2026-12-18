package runner

import (
	"slices"
	"strings"
	"testing"

	"github.com/suguru/go-compose/internal/compose"
)

func TestUlimitsPreserveArgsAndUnits(t *testing.T) {
	args := []string{"app", "two words", "$(echo hello)", ""}
	if !slices.Equal(withUlimits(nil, args), args) {
		t.Fatal("wrapped command without limits")
	}
	limits := []compose.Ulimit{{Name: "memlock", Soft: 4096, Hard: -1}}
	got := withUlimits(limits, args)
	if !slices.Equal(got[4:], args) || strings.Contains(got[2], "echo hello") {
		t.Fatalf("unexpected argv %q", got)
	}
	for _, want := range []string{"--memlock=4096:unlimited", "ulimit -SHl unlimited", "ulimit -Sl 4"} {
		if !strings.Contains(got[2], want) {
			t.Errorf("missing %q in %s", want, got[2])
		}
	}
	limits[0].Soft = 4097
	if !strings.Contains(withUlimits(limits, args)[2], "requires prlimit") {
		t.Fatal("inexact byte limit must require prlimit")
	}
}

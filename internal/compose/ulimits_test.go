package compose

import (
	"slices"
	"strings"
	"testing"
)

func TestParseUlimits(t *testing.T) {
	t.Setenv("OPEN_FILES", "65536")
	plan, _, err := Parse([]byte(`services:
  search:
    image: demo
    ulimits:
      memlock: {soft: -1, hard: -1}
      nofile: ${OPEN_FILES}
      nproc: {soft: 0, hard: -1}
`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Ulimit{{"memlock", -1, -1}, {"nofile", 65536, 65536}, {"nproc", 0, -1}}
	if !slices.Equal(plan[0].Ulimits, want) {
		t.Fatal(plan[0].Ulimits)
	}
}

func TestRejectInvalidUlimits(t *testing.T) {
	for input, field := range map[string]string{
		"[]":                            "",
		"{unknown: 1}":                  ".unknown",
		"{nofile: -2}":                  ".nofile",
		"{nofile: false}":               ".nofile",
		"{nofile: {soft: 3}}":           ".nofile",
		"{nofile: {soft: 3, hard: 2}}":  ".nofile.soft",
		"{nofile: {soft: -1, hard: 2}}": ".nofile.soft",
		"{nofile: {soft: 0, hard: '1; echo hi'}}": ".nofile.hard",
		"{nofile: {other: 1}}":                    ".nofile.other",
	} {
		_, _, err := Parse([]byte("services: {app: {image: demo, ulimits: " + input + "}}"))
		if err == nil || !strings.Contains(err.Error(), "services.app.ulimits"+field) {
			t.Errorf("%s: %v", input, err)
		}
	}
}

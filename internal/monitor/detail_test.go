package monitor

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/suguru/go-compose/internal/compose"
)

func TestDetail(t *testing.T) {
	d := &dashboard{rows: map[string]*row{"client": {}, "db": {}}, reloads: make(chan string, 1)}
	d.State("db", "running")
	d.State("db", "healthy")
	m := model{dashboard: d, selected: 1, width: 80, height: 24, collapsed: map[string]bool{"db": true}, plan: []compose.Service{{Name: "client"}, {Name: "db", Image: "postgres", Env: []string{"PASSWORD=secret"}, Command: []string{"secret"}}}}
	press := func(key rune) string {
		next, _ := m.Update(tea.KeyPressMsg{Code: key})
		m = next.(model)
		return ansi.Strip(m.frame())
	}
	fmt.Fprintln(d.Output("client", false), "unrelated")
	out := d.Output("db", false)
	for i := 1; i <= 305; i++ {
		fmt.Fprintf(out, "message %03d\n", i)
	}
	f := press(tea.KeySpace)
	if !strings.Contains(f, "postgres") || !strings.Contains(f, "healthy") || strings.Contains(f, "secret") || strings.Contains(f, "unrelated") || !strings.Contains(f, "message 305") || len(d.rows["db"].logs) != historyLimit {
		t.Fatal(f)
	}
	f = press(tea.KeyPgUp)
	fmt.Fprintln(d.Output("db", true), "latest")
	if !strings.Contains(f, "PAUSED") || strings.Contains(m.frame(), "latest") || !strings.HasSuffix(ansi.Strip(m.frame()), "message 292") {
		t.Fatal(f)
	}
	if f = press(tea.KeyHome); !strings.Contains(f, "message 007") || strings.Contains(f, "message 006") {
		t.Fatal(f)
	}
	if f = press(tea.KeyEnd); !strings.Contains(f, "! latest") || !strings.Contains(f, "1 stderr") {
		t.Fatal(f)
	}
	if f = press(tea.KeyTab); strings.Contains(f, "postgres") || strings.Count(f, "message ") != 20 {
		t.Fatal(f)
	}
	press('r')
	select {
	case name := <-d.reloads:
		if name != "db" {
			t.Fatal(name)
		}
	default:
		t.Fatal("missing reload")
	}
	if f = press(tea.KeyEsc); m.detail || !m.collapsed["db"] || m.selected != 1 || strings.Contains(f, "latest") {
		t.Fatal(f)
	}
	press(tea.KeySpace)
	for h := 1; h <= 25; h++ {
		m.width, m.height = 24, h
		f := m.frame()
		if strings.Count(f, "\n") >= h {
			t.Fatal(f)
		}
		for line := range strings.SplitSeq(f, "\n") {
			if ansi.StringWidth(line) > 24 {
				t.Fatal(line)
			}
		}
	}
	press(tea.KeySpace)
	if m.detail {
		t.Fatal("space should close detail")
	}
}

func TestMetricHistory(t *testing.T) {
	r := &row{}
	for i := range 65 {
		r.metrics.record(float64(i), 42, 256, []byte("0.5 0.3 0.1 1/20 123"))
	}
	if len(r.metrics.cpu) != 60 || r.metrics.cpu[0] != 5 || r.metrics.peakCPU != 64 || !strings.Contains(r.metrics.load, "1/20") {
		t.Fatal(r.metrics)
	}
	if got := sparkline([]float64{3, -1, 0, 100}, 3, 100); got != "·▁█" {
		t.Fatal(got)
	}
	d := dashboard{rows: map[string]*row{"web": r}}
	d.State("web", "restarting")
	if r.restarts != 1 || len(r.metrics.mem) != 0 || r.metrics.peakCPU != 0 {
		t.Fatal(r)
	}
}

func TestPortBindError(t *testing.T) {
	ports := []compose.Port{{Host: 8080, Guest: 80}, {Host: 59090, Guest: 90}}
	d := &dashboard{rows: map[string]*row{"web": {}}}
	m := model{dashboard: d, plan: []compose.Service{{Name: "web", Ports: ports}}, width: 80, height: 24}
	d.State("web", "starting")
	d.PortError("web", ports[1], fmt.Errorf("bind: address already in use"))
	d.State("web", "running")
	if f := ansi.Strip(m.frame()); !strings.Contains(f, "bind error 59090") || !strings.Contains(f, "running") {
		t.Fatal(f)
	}
	m.width = 120
	m.detail = true
	if f := ansi.Strip(m.frame()); !strings.Contains(f, "bind error 59090:90 (bind: address already in use)") || !strings.Contains(f, "8080:80") {
		t.Fatal(f)
	}
	d.State("web", "restarting")
	d.State("web", "starting")
	d.State("web", "running")
	if f := ansi.Strip(m.frame()); strings.Contains(f, "bind error") || !strings.Contains(f, "[8080:80 59090:90]") {
		t.Fatal(f)
	}
}

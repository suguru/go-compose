package monitor

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/suguru/go-compose/internal/compose"
)

func TestStats(t *testing.T) {
	a := cpuTicks([]byte("cpu 1 0 0 9 0 0 0 0 0 0"))
	b := cpuTicks([]byte("cpu 3 0 1 15 1 0 0 0 2 0"))
	if math.Abs(b.percent(a)-30) > 0.001 || a.percent(ticks{}) != -1 {
		t.Fatal(a, b)
	}
	used, total := memoryMiB([]byte("MemTotal: 2048 kB\nMemAvailable: 512 kB"))
	missing, _ := memoryMiB(nil)
	if used != 1.5 || total != 2 || missing != -1 {
		t.Fatal("memory")
	}
}
func TestDashboard(t *testing.T) {
	d := dashboard{rows: map[string]*row{"web": {}}}
	d.State("web", "running")
	out := d.Output("web", false)
	fmt.Fprint(out, "rea")
	fmt.Fprintln(out, "dy\033[2J")
	frame := model{dashboard: &d, plan: []compose.Service{{Name: "web"}}, width: 80, height: 20}.View().Content
	if strings.Contains(frame, "\033[2J") || !strings.Contains(frame, "   | ready") || !strings.Contains(frame, "1/1 running") {
		t.Fatal(frame)
	}
}

func TestModelControls(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := model{dashboard: &dashboard{rows: map[string]*row{"web": {}, "db": {}}}, plan: []compose.Service{{Name: "web"}, {Name: "db"}}, cancel: cancel}
	update := func(msg tea.Msg) tea.Cmd {
		next, cmd := m.Update(msg)
		m = next.(model)
		return cmd
	}
	update(tea.WindowSizeMsg{Width: 32, Height: 8})
	v := m.View()
	if !v.AltScreen || strings.Count(v.Content, "\n") >= 8 {
		t.Fatal(v.Content)
	}
	for _, line := range strings.Split(v.Content, "\n") {
		if ansi.StringWidth(line) > 32 {
			t.Fatal(line)
		}
	}
	for _, key := range []rune{'j', tea.KeyDown, 'k', tea.KeyUp} {
		update(tea.KeyPressMsg{Code: key})
		want := 0
		if key == 'j' || key == tea.KeyDown {
			want = 1
		}
		if m.selected != want {
			t.Fatalf("key %v: selected %d", key, m.selected)
		}
	}
	if cmd := update(tea.KeyPressMsg{Code: 'q'}); cmd != nil || ctx.Err() == nil || !m.quit || !m.stopping {
		t.Fatal("expected cancellation without immediate exit")
	}
	if cmd := update(stackDoneMsg{}); cmd == nil {
		t.Fatal("expected quit after cleanup")
	}
}

func TestInterrupt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	next, _ := model{cancel: cancel}.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if ctx.Err() == nil || next.(model).quit {
		t.Fatal("Ctrl-C should interrupt the stack")
	}
}

func TestServiceLogTails(t *testing.T) {
	d := &dashboard{rows: map[string]*row{"web": {}, "db": {}}}
	m := model{dashboard: d, plan: []compose.Service{{Name: "web"}, {Name: "db"}}, width: 80, height: 30}
	web, db := d.Output("web", false), d.Output("db", false)
	fmt.Fprintln(db, "listening")
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(web, "request %02d\n", i)
	}
	fmt.Fprintln(d.Output("web", true), "timeout")
	frame := ansi.Strip(m.frame())
	rows := strings.Split(frame, "\n")
	if len(rows) != 18 || !strings.HasPrefix(rows[3], "> ▾ web ") || !strings.HasPrefix(rows[16], "  ▾ db ") || rows[17] != "   | listening" || rows[15] != "   ! timeout" {
		t.Fatal(frame)
	}
	for i := 4; i <= 14; i++ {
		if rows[i] != fmt.Sprintf("   | request %02d", i) {
			t.Fatal(frame)
		}
	}
	m.height = 6
	if frame := ansi.Strip(m.frame()); !strings.HasSuffix(frame, "   | request 14\n   ! timeout") {
		t.Fatal(frame)
	}
	m.selected = 1
	if frame := ansi.Strip(m.frame()); !strings.HasSuffix(frame, "   | listening") || strings.Contains(frame, "timeout") {
		t.Fatal(frame)
	}
}

func TestToggleServiceLogs(t *testing.T) {
	d := &dashboard{rows: map[string]*row{"web": {}, "db": {}}}
	m := model{dashboard: d, plan: []compose.Service{{Name: "web"}, {Name: "db"}}, width: 80, height: 30}
	web := d.Output("web", false)
	fmt.Fprintln(web, "old request")
	fmt.Fprintln(d.Output("db", false), "listening")
	press := func(key rune) string {
		next, _ := m.Update(tea.KeyPressMsg{Code: key})
		m = next.(model)
		return ansi.Strip(m.frame())
	}
	if f := press(tea.KeyEnter); !strings.Contains(f, "> ▸ web") || strings.Contains(f, "old request") || !strings.Contains(f, "listening") {
		t.Fatal(f)
	}
	for i := range 13 {
		fmt.Fprintf(web, "new request %02d\n", i)
	}
	if f := press(tea.KeyDown); !strings.Contains(f, "> ▾ db") || !strings.Contains(f, "  ▸ web") || strings.Contains(f, "new request") {
		t.Fatal(f)
	}
	press(tea.KeyEnter)
	press(tea.KeyUp)
	f := press(tea.KeyEnter)
	if !strings.Contains(f, "> ▾ web") || strings.Contains(f, "listening") || strings.Count(f, "new request") != 12 || !strings.Contains(f, "new request 12") {
		t.Fatal(f)
	}
}

func TestReloadSelectedService(t *testing.T) {
	d := &dashboard{rows: map[string]*row{"web": {state: "running"}, "db": {state: "healthy"}}, reloads: make(chan string, 1)}
	m := model{dashboard: d, plan: []compose.Service{{Name: "web"}, {Name: "db"}}, selected: 1}
	press := func() { m.Update(tea.KeyPressMsg{Code: 'r'}) }
	press()
	press()
	select {
	case name := <-d.Reloads():
		if name != "db" {
			t.Fatal(name)
		}
	default:
		t.Fatal("missing reload")
	}
	d.State("db", "restarting")
	press()
	d.State("db", "running")
	m.stopping = true
	press()
	if len(d.reloads) != 0 {
		t.Fatal("unexpected reload")
	}
}

func TestDashboardFollowsBuild(t *testing.T) {
	d := &dashboard{rows: map[string]*row{"web": {}, "search": {}}}
	m := model{dashboard: d, plan: []compose.Service{{Name: "web"}, {Name: "search"}}, width: 90, height: 6}
	fmt.Fprint(d.Output("web", false), "previous\nprevious\n")
	d.State("search", "building")
	out := d.Output("search", false)
	fmt.Fprint(out, "10%\r50%\r")
	fmt.Fprint(out, "\n")
	fmt.Fprintln(d.Output("search", true), "warning")
	next, _ := m.Update(refreshMsg{})
	m = next.(model)
	frame := ansi.Strip(m.frame())
	if m.selected != 1 || !strings.Contains(frame, "50%") || !strings.Contains(frame, "! warning") {
		t.Fatal(frame)
	}
	m.selected = 0
	next, _ = m.Update(refreshMsg{})
	if next.(model).selected != 0 {
		t.Fatal("manual selection lost")
	}
	var tail strings.Builder
	d.printPreparationTail(&tail)
	if tail.String() != "search | 10%\nsearch | 50%\nsearch ! warning\n" {
		t.Fatal(tail.String())
	}
}

func TestDashboardFollowsPull(t *testing.T) {
	d := &dashboard{rows: map[string]*row{"api": {}, "db": {}}}
	m := model{dashboard: d, plan: []compose.Service{{Name: "api"}, {Name: "db"}}, width: 100, height: 5}
	d.State("db", "pulling")
	fmt.Fprintln(d.Output("db", false), "Downloading abc  50%")
	next, _ := m.Update(refreshMsg{})
	frame := ansi.Strip(next.(model).frame())
	if !strings.Contains(frame, "> ▾ db") || !strings.Contains(frame, "pulling") || !strings.Contains(frame, "50%") {
		t.Fatal(frame)
	}
}

func TestPreparedClearsOnlyServicePreparationLogs(t *testing.T) {
	for _, state := range []string{"pulling", "building"} {
		t.Run(state, func(t *testing.T) {
			d := &dashboard{rows: map[string]*row{"app": {}, "db": {}}}
			m := model{dashboard: d, plan: []compose.Service{{Name: "app"}, {Name: "db"}}, width: 100, height: 10, detail: true, logsOnly: true}
			fmt.Fprintln(d.Output("db", false), "other service")
			d.State("app", state)
			fmt.Fprint(d.Output("app", true), strings.Repeat("progress\n", 20))
			m.detailKey(tea.KeyPressMsg{Code: tea.KeyHome})
			m.detailKey(tea.KeyPressMsg{Code: tea.KeyRight})
			d.State("app", "prepared")
			d.State("app", "starting")
			fmt.Fprintln(d.Output("app", false), "first line")
			d.State("app", "running")
			frame := ansi.Strip(m.frame())
			if !strings.Contains(frame, "LIVE") || !strings.Contains(frame, "1 lines   0 stderr") || !strings.Contains(frame, "first line") || strings.Contains(frame, "progress") {
				t.Fatal(frame)
			}
			m.detail = false
			d.State("app", "restarting")
			d.State("app", "starting")
			frame = ansi.Strip(m.frame())
			if !strings.Contains(frame, "first line") || !strings.Contains(frame, "other service") || strings.Contains(frame, "progress") {
				t.Fatal(frame)
			}
		})
	}
}

type failedExit struct{ error }

func (failedExit) ExitCode() int { return 17 }

func TestDashboardRetainsExitedService(t *testing.T) {
	d := &dashboard{rows: map[string]*row{"app": {}, "db": {state: "running"}}, reloads: make(chan string, 1)}
	m := model{dashboard: d, plan: []compose.Service{{Name: "app"}, {Name: "db"}}, width: 100, height: 20}
	for status, err := range map[string]error{"exited 0": nil, "failed 17": failedExit{fmt.Errorf("exit status 17")}} {
		d.State("app", "running")
		fmt.Fprintln(d.Output("app", false), "last message")
		d.ProcessExited("app", err)
		frame := ansi.Strip(m.frame())
		if !strings.Contains(frame, "1/2 running") || !strings.Contains(frame, status) || !strings.Contains(frame, "last message") || !d.rows["app"].started.IsZero() {
			t.Fatal(frame)
		}
		m.Update(tea.KeyPressMsg{Code: 'r'})
		select {
		case name := <-d.reloads:
			if name != "app" {
				t.Fatal(name)
			}
		default:
			t.Fatal("missing reload")
		}
		d.State("app", "restarting")
	}
}

func TestIdleSampling(t *testing.T) {
	r := &row{}
	d := &dashboard{rows: map[string]*row{"web": r}}
	m := model{dashboard: d, plan: []compose.Service{{Name: "web"}}}
	if r.sampleDue(0, 0, 4*time.Second) || !r.sampleDue(0, 0, 5*time.Second) {
		t.Fatal("quiet guest should be sampled every five seconds")
	}
	for _, cpu := range []float64{-1, 1, 50} {
		if !r.sampleDue(cpu, 0, time.Second) {
			t.Fatalf("delayed sample for CPU %v", cpu)
		}
	}
	fmt.Fprintln(d.Output("web", false), "new request")
	if !r.sampleDue(0, 0, time.Second) {
		t.Fatal("log did not wake sampling")
	}
	for _, key := range []rune{tea.KeySpace, tea.KeyEsc, tea.KeySpace, tea.KeySpace} {
		next, _ := m.Update(tea.KeyPressMsg{Code: key})
		m = next.(model)
		if r.sampleDue(0, 1, time.Second) != m.detail {
			t.Fatal("sampling did not follow detail view")
		}
	}
}

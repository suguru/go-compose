package monitor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/suguru/go-compose/internal/compose"
	"github.com/suguru/go-compose/internal/runner"
	"golang.org/x/term"
)

const logLimit = 12

type logHistory struct {
	logs                  []logEntry
	totalLogs, stderrLogs int
	logEnd, column        int
}

type row struct {
	inspecting bool
	portErrors map[compose.Port]string
	logHistory
	restarts        int
	changed         time.Time
	metrics         metrics
	state, cpu, mem string
	exitCode        string
	started         time.Time
}

func (r *row) preparing() bool { return r.state == "building" || r.state == "pulling" }

type dashboard struct {
	mu           sync.Mutex
	rows         map[string]*row
	reloads      chan string
	lastActivity time.Time
}

func (d *dashboard) Reloads() <-chan string { return d.reloads }

func (d *dashboard) reload(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch d.rows[name].state {
	case "running", "checking", "healthy", "unhealthy", "exited", "failed":
		select {
		case d.reloads <- name:
		default:
		}
	}
}

func (d *dashboard) ProcessExited(name string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.rows[name]
	r.started = time.Time{}
	r.cpu, r.mem = "—", "—"
	r.state, r.exitCode = "exited", " 0"
	if err != nil {
		r.state, r.exitCode = "failed", ""
		var exit interface{ ExitCode() int }
		if errors.As(err, &exit) {
			r.exitCode = fmt.Sprintf(" %d", exit.ExitCode())
		} else {
			r.appendLog(true, cleanText(err.Error()))
		}
	}
}

func (d *dashboard) PortError(name string, port compose.Port, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.rows[name]
	if r.portErrors == nil {
		r.portErrors = make(map[compose.Port]string)
	}
	r.portErrors[port] = cleanText(err.Error())
}

func (r *row) portText(ports []compose.Port, detail bool) string {
	if len(ports) == 0 {
		return ""
	}
	if len(r.portErrors) == 0 {
		return fmt.Sprint(ports)
	}
	// Put failures first so they remain visible in narrow terminals.
	var failed, available []string
	for _, p := range ports {
		if reason, ok := r.portErrors[p]; ok {
			label := "bind error " + p.String()
			if detail {
				label += " (" + reason + ")"
			} else {
				label = "\033[1;31m" + label + "\033[0m"
			}
			failed = append(failed, label)
		} else {
			available = append(available, p.String())
		}
	}
	return strings.Join(append(failed, available...), "  ")
}

func (d *dashboard) State(name, state string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.rows[name]
	r.state, r.exitCode = state, ""
	r.changed = time.Now()
	d.lastActivity = r.changed
	if state == "starting" {
		r.portErrors = nil
	}
	// Preparation succeeded. Start fresh before the process can emit output.
	if state == "prepared" {
		r.logHistory = logHistory{}
	}
	if state == "restarting" {
		r.restarts++
		r.metrics = metrics{}
		r.started = time.Time{}
		r.cpu = "—"
		r.mem = "—"
	}
	if state == "running" {
		r.started = time.Now()
	}
}
func (d *dashboard) Output(name string, stderr bool) io.Writer {
	return &lines{emit: func(line string) {
		line = cleanText(line)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.rows[name].appendLog(stderr, line)
		d.lastActivity = time.Now()
	}}
}

func (r *row) appendLog(stderr bool, line string) {
	if len(r.logs) == historyLimit {
		r.logs = r.logs[1:]
	}
	r.totalLogs++
	if stderr {
		r.stderrLogs++
	}
	r.logs = append(r.logs, logEntry{time.Now(), stderr, line})
}

func (m model) frame() string {
	d, h := m.dashboard, m.height
	d.mu.Lock()
	defer d.mu.Unlock()
	var b strings.Builder

	line := func(style, text string) {
		if h <= 0 {
			return
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "\033[%sm%s\033[0m", style, ansi.Truncate(text, max(0, m.width), ""))
		h--
	}
	if m.detail && m.selected < len(m.plan) && !m.stopping {
		m.drawDetail(line)
		return b.String()
	}
	running := 0
	for _, r := range d.rows {
		switch r.state {
		case "running", "healthy", "unhealthy", "checking":
			running++
		}
	}
	if m.stopping {
		line("1;36", " GO-COMPOSE    Stopping services…")
	} else {
		line("1;36", fmt.Sprintf(" GO-COMPOSE %d/%d running  Space details  j/k select  Enter logs  r reload  q stop", running, len(m.plan)))
	}
	line("2", " Loopback only  ·  Exited services stay visible  ·  Guest metrics")
	line("1", "    SERVICE          STATE         CPU        MEMORY    UPTIME  PORTS")
	// Fit the selected service and its tail first, then include earlier
	// services while their complete rows and logs still fit.
	first := m.selected
	remaining := h
	for i := m.selected; i >= 0 && i < len(m.plan); i-- {
		name := m.plan[i].Name
		remaining--
		if !m.collapsed[name] {
			remaining -= min(logLimit, len(d.rows[name].logs))
		}
		if remaining < 0 {
			break
		}
		first = i
	}
	for i := first; i < len(m.plan); i++ {
		s := m.plan[i]
		if h <= 0 {
			break
		}
		r := d.rows[s.Name]
		age := "—"
		color := "33"
		if r.preparing() {
			age = time.Since(r.changed).Truncate(time.Second).String()
		} else if !r.started.IsZero() {
			age = time.Since(r.started).Truncate(time.Second).String()
		}
		switch r.state {
		case "running", "healthy":
			color = "32"
		case "unhealthy", "failed":
			color = "31"
		}
		ports := r.portText(s.Ports, false)
		cursor, fold := " ", "▾"
		if i == m.selected {
			cursor = ">"
			color = "1;" + color
		}
		if m.collapsed[s.Name] {
			fold = "▸"
		}
		line(color, fmt.Sprintf("%s %s %-16.16s %-10s %6s %13s %9s  %s", cursor, fold, s.Name, r.state+r.exitCode, r.cpu, r.mem, age, ports))
		if m.collapsed[s.Name] {
			continue
		}
		// Keep the newest lines visible even when the terminal clips this service.
		for _, entry := range r.logs[max(0, len(r.logs)-min(h, logLimit)):] {
			line("0", "   "+entry.marker()+" "+entry.text)
		}
	}

	return b.String()
}

type refreshMsg struct{}
type stackDoneMsg struct{}

type model struct {
	dashboard               *dashboard
	plan                    []compose.Service
	width, height, selected int
	collapsed               map[string]bool
	cancel                  context.CancelFunc
	done                    <-chan struct{}
	stopping, quit          bool
	detail, logsOnly        bool
	lastPreparation         string
}

func (d *dashboard) refresh() tea.Cmd {
	d.mu.Lock()
	defer d.mu.Unlock()
	interval := time.Second
	if time.Since(d.lastActivity) < time.Second {
		interval = 300 * time.Millisecond
	}
	return tea.Tick(interval, func(time.Time) tea.Msg { return refreshMsg{} })
}

func (m model) Init() tea.Cmd {
	return tea.Batch(m.dashboard.refresh(), func() tea.Msg { <-m.done; return stackDoneMsg{} })
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		if msg.Code == tea.KeySpace && !m.stopping && m.selected < len(m.plan) {
			m.detail = !m.detail
			m.dashboard.mu.Lock()
			r := m.dashboard.rows[m.plan[m.selected].Name]
			r.logEnd, r.column = 0, 0
			r.inspecting = m.detail
			m.dashboard.mu.Unlock()
			m.logsOnly = false
			return m, nil
		}
		if m.detail && m.detailKey(msg) {
			return m, nil
		}
		switch msg.Keystroke() {
		case "q", "ctrl+c":
			if !m.stopping {
				m.stopping = true
				m.quit = msg.Keystroke() == "q"
				m.cancel()
			}
		case "r":
			if !m.stopping && m.selected < len(m.plan) {
				m.dashboard.reload(m.plan[m.selected].Name)
			}
		case "enter":
			if m.selected < len(m.plan) {
				if m.collapsed == nil {
					m.collapsed = make(map[string]bool)
				}
				name := m.plan[m.selected].Name
				m.collapsed[name] = !m.collapsed[name]
			}
		case "j", "down":
			m.selected = min(max(0, len(m.plan)-1), m.selected+1)
		case "k", "up":
			m.selected = max(0, m.selected-1)
		}
	case refreshMsg:
		// Follow each new build or pull once. Leave manual navigation and open
		// service details alone while it is in progress.
		if !m.detail && !m.stopping {
			m.dashboard.mu.Lock()
			for i, s := range m.plan {
				if m.dashboard.rows[s.Name].preparing() && m.lastPreparation != s.Name {
					m.selected, m.lastPreparation = i, s.Name
					break
				}
			}
			m.dashboard.mu.Unlock()
		}
		return m, m.dashboard.refresh()
	case stackDoneMsg:
		return m, tea.Quit
	}
	return m, nil
}

func (m model) View() tea.View {
	v := tea.NewView(m.frame())
	v.AltScreen = true
	return v
}

func Live(parent context.Context, plan []compose.Service, run func(context.Context, []compose.Service, runner.Observer) error) error {
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(in) || !term.IsTerminal(out) {
		return fmt.Errorf("the dashboard requires an interactive terminal. Use up --no-tui for console logs")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	d := &dashboard{rows: map[string]*row{}, reloads: make(chan string, 1)}
	for _, s := range plan {
		d.rows[s.Name] = &row{state: "waiting", cpu: "—", mem: "—"}
	}
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = run(ctx, plan, d)
	}()
	initial := model{dashboard: d, plan: plan, width: 80, height: 24, cancel: cancel, done: done}
	// The CLI owns SIGINT/SIGTERM. Keep the dashboard alive through cleanup.
	final, err := tea.NewProgram(initial, tea.WithoutSignalHandler()).Run()
	cancel()
	<-done
	if err != nil {
		return err
	}
	if final.(model).quit && errors.Is(runErr, context.Canceled) {
		return nil
	}
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		// The alternate screen disappears on exit, including on fast failures.
		d.printPreparationTail(os.Stderr)
	}
	return runErr
}

func (d *dashboard) printPreparationTail(w io.Writer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for name, r := range d.rows {
		if r.preparing() {
			for _, entry := range r.logs[max(0, len(r.logs)-logLimit):] {
				fmt.Fprintln(w, name, entry.marker(), entry.text)
			}
		}
	}
}

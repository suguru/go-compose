package monitor

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const historyLimit = 300

type logEntry struct {
	at     time.Time
	stderr bool
	text   string
}

func (e logEntry) marker() string {
	if e.stderr {
		return "!"
	}
	return "|"
}
func cleanText(text string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, text)
}

func sparkline(samples []float64, width int, scale float64) string {
	if len(samples) == 0 {
		return "—"
	}
	if scale == 0 {
		scale = 1
	}
	levels := []rune("▁▂▃▄▅▆▇█")
	var b strings.Builder
	for _, v := range samples[max(0, len(samples)-max(0, width)):] {
		if v < 0 {
			b.WriteRune('·')
			continue
		}
		b.WriteRune(levels[min(7, int(8*v/scale))])
	}
	return b.String()
}

// Reserve space for the log tail, even on small terminals.
func (m model) infoLines() int {
	if m.logsOnly {
		return 0
	}
	s := m.plan[m.selected]
	n := 7
	for _, show := range []bool{s.Health != nil, len(s.Ports) > 0, len(s.Depends) > 0, len(s.Volumes) > 0} {
		if show {
			n++
		}
	}
	return min(n, max(0, m.height-6))
}
func (m model) logRows() int { return max(0, m.height-3-m.infoLines()) }

// logEnd is an absolute line number. New output won't move the reader's
// position while scrolling. Zero follows the latest output.
func (m *model) detailKey(key tea.KeyPressMsg) bool {
	d := m.dashboard
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.rows[m.plan[m.selected].Name]
	delta := 0
	switch key.Keystroke() {
	case "esc":
		m.detail = false
		r.inspecting = false
	case "tab":
		m.logsOnly = !m.logsOnly
	case "end", "G":
		r.logEnd = 0
	case "home", "g":
		delta = -historyLimit
	case "up", "k":
		delta = -1
	case "down", "j":
		delta = 1
	case "pgup":
		delta = -max(1, m.logRows()-1)
	case "pgdown":
		delta = max(1, m.logRows()-1)
	case "left", "h":
		r.column = max(0, r.column-16)
	case "right", "l":
		r.column = min(8192, r.column+16)
	case "enter": // Keep the overview's fold state.
	default:
		return false
	}
	if delta != 0 {
		firstEnd := r.totalLogs - len(r.logs) + m.logRows()
		end := r.logEnd
		if end == 0 {
			end = r.totalLogs
		}
		r.logEnd = max(firstEnd, max(firstEnd, end)+delta)
		if r.logEnd >= r.totalLogs {
			r.logEnd = 0
		}
	}
	return true
}

func (m model) drawDetail(line func(string, string)) {
	s := m.plan[m.selected]
	r := m.dashboard.rows[s.Name]
	age := "—"
	if !r.started.IsZero() {
		age = time.Since(r.started).Truncate(time.Second).String()
	}
	line("1;36", fmt.Sprintf(" %s   %s   up %s   restarts %d", s.Name, r.state+r.exitCode, age, r.restarts))
	line("2", " Esc back  Tab logs  ↑↓ scroll  ←→ pan  End live  r reload  q stop")
	info := m.infoLines()
	add := func(style, text string) {
		if info > 0 {
			line(style, " "+cleanText(text))
			info--
		}
	}
	if s.Build != nil {
		add("1", "Build  "+s.Build.Context)
	} else {
		add("1", "Image  "+s.Image)
	}
	stats := r.metrics
	width := max(0, m.width-36)
	chart := func(label, current string, values []float64, peak float64, unit string) {
		high := "—"
		if peak > 0 || len(values) > 0 && values[len(values)-1] >= 0 {
			high = fmt.Sprintf("%.1f%s", peak, unit)
		}
		add("36", fmt.Sprintf("%-5s %10s  peak %9s  %s", label, current, high, sparkline(values, width, peak)))
	}
	chart("CPU", r.cpu, stats.cpu, stats.peakCPU, "%")
	chart("RAM", r.mem, stats.mem, stats.peakMem, " MiB")
	caption := "Guest · last 60 samples · scaled to peak"
	if stats.total > 0 {
		caption += fmt.Sprintf(" · %.1f MiB total", stats.total)
	}
	add("2", caption)
	if stats.load == "" {
		stats.load = "Load 1/5/15m  —   Tasks  —"
	}
	add("0", stats.load)
	policy := s.RestartPolicy()
	if policy == "" {
		policy = "no"
	}
	since := "—"
	if !r.changed.IsZero() {
		since = r.changed.Format("15:04:05")
	}
	add("0", fmt.Sprintf("Restart  %s   State since  %s", policy, since))
	if h := s.Health; h != nil {
		add("0", fmt.Sprintf("Probe  every %s   timeout %s   retries %d   grace %s", h.Interval, h.Timeout, h.Retries, h.StartPeriod))
	}
	if len(s.Ports) > 0 {
		add("0", "TCP  127.0.0.1  "+r.portText(s.Ports, true))
	}
	if len(s.Depends) > 0 {
		add("0", "Depends on  "+strings.Join(s.Depends, ", "))
	}
	if len(s.Volumes) > 0 {
		add("0", fmt.Sprintf("Mounts  %v", s.Volumes))
	}
	dir := s.Dir
	if dir == "" {
		dir = "image default"
	}
	add("0", fmt.Sprintf("Working dir  %s   Env overrides  %d", dir, len(s.Env)))
	count := m.logRows()
	end := len(r.logs)
	mode := "LIVE"
	if r.logEnd > 0 {
		end = min(end, max(count, r.logEnd-(r.totalLogs-len(r.logs))))
		mode = fmt.Sprintf("PAUSED  +%d", len(r.logs)-end)
	}
	line("1;36", fmt.Sprintf(" LOGS  %s    %d lines   %d stderr   %d retained", mode, r.totalLogs, r.stderrLogs, len(r.logs)))
	if end == 0 {
		line("2", " Waiting for output…")
	}
	for _, entry := range r.logs[max(0, end-count):end] {
		style := "0"
		if entry.stderr {
			style = "33"
		}
		text := entry.text
		if r.column > 0 {
			text = ansi.TruncateLeft(text, r.column, "…")
		}
		line(style, " "+entry.at.Format("15:04:05")+" "+entry.marker()+" "+text)
	}
}

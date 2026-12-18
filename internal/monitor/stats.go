package monitor

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	linux "github.com/goccy/go-linux"
)

type ticks struct{ total, idle uint64 }

func cpuTicks(data []byte) ticks {
	fields := strings.Fields(strings.SplitN(string(data), "\n", 2)[0])
	if len(fields) < 5 || fields[0] != "cpu" {
		return ticks{}
	}
	var t ticks
	// Guest and guest_nice are already included in user and nice.
	for i, v := range fields[1:min(len(fields), 9)] {
		n, e := strconv.ParseUint(v, 10, 64)
		if e != nil {
			return ticks{}
		}
		t.total += n
		if i == 3 || i == 4 {
			t.idle += n
		}
	}
	return t
}
func (t ticks) percent(prev ticks) float64 {
	if prev.total == 0 || t.total <= prev.total || t.idle < prev.idle || t.idle-prev.idle > t.total-prev.total {
		return -1
	}
	return 100 * (1 - float64(t.idle-prev.idle)/float64(t.total-prev.total))
}
func memoryMiB(data []byte) (float64, float64) {
	var total, avail int64 = 0, -1
	for line := range strings.SplitSeq(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, e := strconv.ParseInt(f[1], 10, 64)
		if e != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			total = n
		case "MemAvailable:":
			avail = n
		}
	}
	if total <= 0 || avail < 0 || avail > total {
		return -1, 0
	}
	return float64(total-avail) / 1024, float64(total) / 1024
}

// Each /proc read wakes the guest. Check host-side activity every second
// but let a quiet guest sleep for up to five seconds between samples.
func (r *row) sampleDue(cpu float64, logs int, elapsed time.Duration) bool {
	return r.inspecting || r.totalLogs != logs || cpu < 0 || cpu >= 1 || elapsed >= 5*time.Second
}

func (d *dashboard) Sample(ctx context.Context, name string, vm *linux.Machine) {
	fs, err := vm.FS(ctx)
	if err != nil {
		return
	}
	defer fs.Close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var prev ticks
	var logs int
	for ctx.Err() == nil {
		stat, _ := fs.ReadFile("proc/stat")
		mem, _ := fs.ReadFile("proc/meminfo")
		load, _ := fs.ReadFile("proc/loadavg")
		t := cpuTicks(stat)
		cpu := t.percent(prev)
		used, total := memoryMiB(mem)
		d.mu.Lock()
		if ctx.Err() != nil {
			d.mu.Unlock()
			return
		}
		r := d.rows[name]
		r.cpu, r.mem = "—", "—"
		if cpu >= 0 {
			r.cpu = fmt.Sprintf("%.1f%%", cpu)
		}
		if used >= 0 {
			r.mem = fmt.Sprintf("%.1f MiB", used)
		}
		r.metrics.record(cpu, used, total, load)
		d.mu.Unlock()
		prev = t
		for elapsed := time.Second; ; elapsed += time.Second {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			d.mu.Lock()
			due := r.sampleDue(cpu, logs, elapsed)
			logs = r.totalLogs
			d.mu.Unlock()
			if due {
				break
			}
		}
	}
}

// Samples cover the current guest only. Negative values mark missing readings.
type metrics struct {
	cpu, mem                []float64
	total, peakCPU, peakMem float64
	load                    string
}

func (m *metrics) record(cpu, used, total float64, load []byte) {
	if len(m.cpu) == 60 {
		m.cpu = m.cpu[1:]
		m.mem = m.mem[1:]
	}
	m.cpu = append(m.cpu, cpu)
	m.mem = append(m.mem, used)
	m.total = total
	m.peakCPU = max(cpu, m.peakCPU)
	m.peakMem = max(used, m.peakMem)
	m.load = ""
	if f := strings.Fields(string(load)); len(f) >= 4 {
		m.load = fmt.Sprintf("Load 1/5/15m  %s   Tasks (running/total)  %s", strings.Join(f[:3], "  "), f[3])
	}
}

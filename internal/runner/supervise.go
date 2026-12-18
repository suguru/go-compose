package runner

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/suguru/go-compose/internal/compose"
)

// Interactive observers keep the stack open to inspect or restart exited services.
type exitObserver interface {
	ProcessExited(name string, err error)
}

type attempt struct {
	process
	vm     io.Closer
	cancel context.CancelFunc
	done   chan struct{}
}

type event struct {
	name    string
	attempt *attempt
	state   string
	err     error
}

type startResult struct {
	name    string
	ctx     context.Context
	attempt *attempt
	err     error
}

// Hand every start back to the supervisor, even after cancellation. It owns
// shutdown order and must collect late guests before releasing their mounts.
func startService(ctx context.Context, s compose.Service, start startFunc, starts chan<- startResult, events chan<- event) {
	if err := ctx.Err(); err != nil {
		starts <- startResult{name: s.Name, err: err}
		return
	}
	child, stop := context.WithCancel(ctx)
	cmd, vm, err := start(child, s)
	if err != nil {
		stop()
		if vm != nil {
			vm.Close()
		}
		starts <- startResult{name: s.Name, err: err}
		return
	}
	a := &attempt{cmd, vm, stop, make(chan struct{})}
	starts <- startResult{name: s.Name, ctx: child, attempt: a}
	err = cmd.Wait()
	close(a.done)
	select {
	case events <- event{s.Name, a, "exited", err}:
	case <-child.Done():
	}
}

type serviceState struct {
	current *attempt
	retries int
	status  string
	job     bool
	started bool
}

func (a *attempt) close() error {
	a.cancel()
	select {
	case <-a.done:
	default:
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.Stop(ctx)
		select {
		case <-a.done:
		case <-ctx.Done():
		}
	}
	return a.vm.Close()
}

func shouldRestart(s compose.Service, retries int, err error) bool {
	switch s.Restart {
	case "always", "unless-stopped":
		return true
	case "on-failure":
		return err != nil && (s.MaxRetries == 0 || retries < s.MaxRetries)
	}
	return false
}

func ready(s compose.Service, states map[string]*serviceState) (bool, error) {
	for _, name := range s.Depends {
		dep := states[name]
		switch s.Conditions[name] {
		case "service_healthy":
			if dep.status == "unhealthy" {
				return false, fmt.Errorf("%s: dependency %s is unhealthy", s.Name, name)
			}
			if dep.status != "healthy" {
				return false, nil
			}
		case "service_completed_successfully":
			if dep.status != "completed" {
				return false, nil
			}
		default:
			if dep.current == nil && dep.status != "completed" {
				return false, nil
			}
		}
	}
	return true, nil
}

// Only the supervisor changes service state. Events carry their attempt so
// late health results cannot mark a replacement guest ready.
func supervise(parent context.Context, plan []compose.Service, view Observer, start startFunc) (result error) {
	ctx, cancel := context.WithCancel(parent)
	events := make(chan event)
	starts := make(chan startResult)
	pending := 0
	var reloads <-chan string
	if controls, ok := view.(interface{ Reloads() <-chan string }); ok {
		reloads = controls.Reloads()
	}
	states := map[string]*serviceState{}
	services := map[string]compose.Service{}
	for _, s := range plan {
		states[s.Name] = &serviceState{}
		services[s.Name] = s
		for name, cond := range s.Conditions {
			if cond == "service_completed_successfully" {
				states[name].job = true
			}
		}
	}
	defer func() {
		cancel()
		for pending > 0 {
			r := <-starts
			pending--
			states[r.name].current = r.attempt
		}
		for i := len(plan) - 1; i >= 0; i-- {
			name := plan[i].Name
			if a := states[name].current; a != nil {
				view.State(name, "stopping")
				if err := a.close(); err != nil && result == nil {
					result = err
				}
				view.State(name, "stopped")
			}
		}
	}()
	for {
		for _, s := range plan {
			if err := ctx.Err(); err != nil {
				return err
			}
			st := states[s.Name]
			if st.status != "" {
				continue
			}
			// Dependency conditions gate initial startup only.
			ok := true
			var err error
			if !st.started {
				ok, err = ready(s, states)
			}
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			st.status = "starting"
			view.State(s.Name, st.status)
			pending++
			go startService(ctx, s, start, starts, events)
		}
		var e event
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r := <-starts:
			pending--
			st := states[r.name]
			st.current = r.attempt
			if err := ctx.Err(); err != nil {
				return err
			}
			if r.err != nil {
				return fmt.Errorf("%s: %w", r.name, r.err)
			}
			st.started = true
			st.status = "running"
			view.State(r.name, st.status)
			s := services[r.name]
			if s.Health != nil {
				probe, ok := r.attempt.process.(prober)
				if !ok {
					return fmt.Errorf("%s: runtime cannot probe", r.name)
				}
				st.status = "checking"
				view.State(s.Name, st.status)
				go watchHealth(r.ctx, s, probe, func(status string) {
					select {
					case events <- event{s.Name, r.attempt, status, nil}:
					case <-r.ctx.Done():
					}
				})
			}
			continue
		case name, open := <-reloads:
			if !open {
				reloads = nil
				continue
			}
			st := states[name]
			if st == nil || (st.current == nil && st.status != "exited" && st.status != "completed") {
				continue
			}
			old := st.current
			st.current = nil
			view.State(name, "restarting")
			if old != nil {
				if err := old.close(); err != nil {
					return fmt.Errorf("%s: reload: %w", name, err)
				}
			}
			st.status = ""
			st.retries = 0
			continue
		case e = <-events:
		}
		st := states[e.name]
		if st.current != e.attempt {
			continue
		}
		s := services[e.name]
		switch e.state {
		case "retry":
			st.status = ""
		case "exited":
			st.current = nil
			if err := e.attempt.close(); err != nil && e.err == nil {
				return err
			}
			if shouldRestart(s, st.retries, e.err) {
				delay := min(100*time.Millisecond<<min(st.retries, 7), 10*time.Second)
				st.retries++
				st.status = "restarting"
				view.State(s.Name, st.status)
				go func() {
					select {
					case <-ctx.Done():
						return
					case <-time.After(delay):
					}
					select {
					case <-ctx.Done():
					case events <- event{name: s.Name, state: "retry"}:
					}
				}()
				continue
			}
			st.status = "exited"
			if st.job && e.err == nil {
				st.status = "completed"
			}
			if observer, ok := view.(exitObserver); ok {
				observer.ProcessExited(s.Name, e.err)
				continue
			}
			view.State(s.Name, "exited")
			if e.err != nil {
				return fmt.Errorf("%s: %w", s.Name, e.err)
			}
			if !st.job {
				return nil
			}
		default:
			st.status = e.state
			view.State(s.Name, st.status)
		}
	}
}

type prober interface {
	Probe(context.Context, []string) error
}

func watchHealth(ctx context.Context, s compose.Service, p prober, notify func(string)) {
	h := s.Health
	deadline := time.Now().Add(h.StartPeriod)
	failures := 0
	status := "checking"
	for {
		interval := h.Interval
		warm := status == "checking" && time.Now().Before(deadline)
		if warm && h.StartInterval > 0 {
			interval = h.StartInterval
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
		started := time.Now()
		probeCtx, cancel := context.WithTimeout(ctx, h.Timeout)
		err := p.Probe(probeCtx, h.Args)
		cancel()
		if ctx.Err() != nil {
			return
		}
		next := status
		if err == nil {
			failures = 0
			next = "healthy"
		} else if status != "checking" || !started.Before(deadline) {
			failures++
			if failures >= h.Retries {
				next = "unhealthy"
			}
		}
		if next != status {
			notify(next)
			status = next
		}
	}
}

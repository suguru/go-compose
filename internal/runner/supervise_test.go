package runner

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/suguru/go-compose/internal/compose"
)

type stubProcess struct {
	fake
	failure error
	probe   func(context.Context) error
}

func (p stubProcess) Wait() error                                 { <-p.done; return p.failure }
func (p stubProcess) Probe(ctx context.Context, _ []string) error { return p.probe(ctx) }
func stub(exit bool, err error) stubProcess {
	p := stubProcess{fake: fake{make(chan struct{})}, failure: err}
	if exit {
		close(p.done)
	}
	return p
}

type closer func() error

func (c closer) Close() error { return c() }

func TestRestartLimit(t *testing.T) {
	fail := errors.New("failure")
	var starts, closed int
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := supervise(ctx, []compose.Service{{Name: "worker", Restart: "on-failure", MaxRetries: 2}}, silent{}, func(context.Context, compose.Service) (process, io.Closer, error) {
		if starts != closed {
			t.Fatal("old machine still open")
		}
		starts++
		return stub(true, fail), closer(func() error { closed++; return nil }), nil
	})
	if !errors.Is(err, fail) || starts != 3 || closed != 3 {
		t.Fatal(starts, closed, err)
	}
	for _, policy := range []string{"always", "unless-stopped", "no", "on-failure"} {
		if shouldRestart(compose.Service{Restart: policy}, 1, nil) != (policy == "always" || policy == "unless-stopped") {
			t.Fatal(policy)
		}
	}
}

func TestHealthGate(t *testing.T) {
	for _, success := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		plan := []compose.Service{
			{Name: "db", Health: &compose.Healthcheck{Interval: time.Millisecond, Timeout: 5 * time.Millisecond, Retries: 2}},
			{Name: "client", Depends: []string{"db"}, Conditions: map[string]string{"db": "service_healthy"}},
		}
		var starts []string
		err := supervise(ctx, plan, silent{}, func(_ context.Context, s compose.Service) (process, io.Closer, error) {
			starts = append(starts, s.Name)
			p := stub(s.Name == "client", nil)
			p.probe = func(ctx context.Context) error {
				if success {
					return nil
				}
				<-ctx.Done()
				return ctx.Err()
			}
			return p, closer(func() error { return nil }), nil
		})
		cancel()
		if success {
			if err != nil || !slices.Equal(starts, []string{"db", "client"}) {
				t.Fatal(starts, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "unhealthy") || len(starts) != 1 {
			t.Fatal(starts, err)
		}
	}
}

func TestCompletionGate(t *testing.T) {
	plan := []compose.Service{{Name: "init"}, {Name: "web", Depends: []string{"init"}, Conditions: map[string]string{"init": "service_completed_successfully"}}}
	var starts []string
	err := supervise(t.Context(), plan, silent{}, func(_ context.Context, s compose.Service) (process, io.Closer, error) {
		starts = append(starts, s.Name)
		return stub(true, nil), closer(func() error { return nil }), nil
	})
	if err != nil || !slices.Equal(starts, []string{"init", "web"}) {
		t.Fatal(starts, err)
	}
}

type reloadObserver struct {
	silent
	requests chan string
}

func (o reloadObserver) Reloads() <-chan string { return o.requests }

func TestReloadRestartsOnlySelectedService(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	o := reloadObserver{requests: make(chan string, 1)}
	plan := []compose.Service{
		{Name: "web", Health: &compose.Healthcheck{Interval: time.Millisecond, Timeout: time.Second, Retries: 1}},
		{Name: "client", Depends: []string{"web"}, Conditions: map[string]string{"web": "service_healthy"}},
	}
	var starts, closed []string
	err := supervise(ctx, plan, o, func(_ context.Context, s compose.Service) (process, io.Closer, error) {
		starts = append(starts, s.Name)
		p := stub(false, nil)
		p.probe = func(context.Context) error { return nil }
		if s.Name == "client" {
			o.requests <- "web"
		}
		if len(starts) == 3 {
			if !slices.Equal(closed, []string{"web"}) {
				t.Fatal(closed)
			}
			p.probe = func(context.Context) error { cancel(); return nil }
		}
		return p, closer(func() error { closed = append(closed, s.Name); return nil }), nil
	})
	if !errors.Is(err, context.Canceled) || !slices.Equal(starts, []string{"web", "client", "web"}) || !slices.Equal(closed, []string{"web", "client", "web"}) {
		t.Fatal(err, starts, closed)
	}
}

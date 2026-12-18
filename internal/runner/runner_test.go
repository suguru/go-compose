package runner

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/suguru/go-compose/internal/compose"
)

type silent struct{}

func (silent) State(string, string)          {}
func (silent) Output(string, bool) io.Writer { return io.Discard }

type fake struct{ done chan struct{} }

func (f fake) Wait() error                { <-f.done; return nil }
func (f fake) Stop(context.Context) error { close(f.done); return nil }

func TestCleanup(t *testing.T) {
	for _, fail := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var ports []string
		first := fake{make(chan struct{})}
		failure := errors.New("start failed")
		err := supervise(ctx, []compose.Service{{Name: "db"}, {Name: "api", Depends: []string{"db"}}}, silent{}, func(_ context.Context, s compose.Service) (process, io.Closer, error) {
			l, e := net.Listen("tcp", "127.0.0.1:0")
			if e != nil {
				return nil, nil, e
			}
			ports = append(ports, l.Addr().String())
			if s.Name == "db" {
				return first, l, nil
			}
			if fail {
				return nil, l, failure
			}
			cancel()
			return fake{make(chan struct{})}, l, nil
		})
		if fail && !errors.Is(err, failure) || !fail && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		select {
		case <-first.done:
		default:
			t.Fatal("db still running")
		}
		for _, port := range ports {
			l, e := net.Listen("tcp", port)
			if e != nil {
				t.Fatal(e)
			}
			l.Close()
		}
	}
}

func TestParallelStartCleansUpLateGuest(t *testing.T) {
	for _, fail := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		started := make(chan struct{})
		late := fake{make(chan struct{})}
		failure := errors.New("startup failure")
		var port string
		plan := []compose.Service{{Name: "slow"}, {Name: "peer"}, {Name: "dependent", Depends: []string{"slow"}}}
		err := supervise(ctx, plan, silent{}, func(ctx context.Context, s compose.Service) (process, io.Closer, error) {
			switch s.Name {
			case "slow":
				l, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					return nil, nil, err
				}
				port = l.Addr().String()
				close(started)
				<-ctx.Done()
				return late, l, nil
			case "peer":
				select {
				case <-started:
				case <-ctx.Done():
					return nil, nil, ctx.Err()
				}
				if fail {
					return nil, nil, failure
				}
				cancel()
				return nil, nil, ctx.Err()
			default:
				return nil, nil, errors.New("dependent started while slow still initializing")
			}
		})
		cancel()
		if fail && !errors.Is(err, failure) || !fail && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		select {
		case <-late.done:
		default:
			t.Fatal("late guest still running")
		}
		l, err := net.Listen("tcp", port)
		if err != nil {
			t.Fatal(err)
		}
		l.Close()
	}
}

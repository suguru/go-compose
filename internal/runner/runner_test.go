package runner

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"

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
		err := supervise(ctx, []compose.Service{{Name: "db"}, {Name: "api"}}, silent{}, func(_ context.Context, s compose.Service) (process, io.Closer, error) {
			l, e := net.Listen("tcp", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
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

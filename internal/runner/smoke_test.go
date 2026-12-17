package runner_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/suguru/go-compose/internal/compose"
	"github.com/suguru/go-compose/internal/monitor"
	"github.com/suguru/go-compose/internal/runner"
)

type smokeObserver struct {
	monitor.Plain
	ready chan struct{}
}

func (o smokeObserver) Output(name string, stderr bool) io.Writer {
	if name == "client" && !stderr {
		return o
	}
	return o.Plain.Output(name, stderr)
}
func (o smokeObserver) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "ready") {
		select {
		case o.ready <- struct{}{}:
		default:
		}
	}
	return len(p), nil
}

func TestSmoke(t *testing.T) {
	if os.Getenv("GO_COMPOSE_SMOKE") != "1" {
		t.Skip("set GO_COMPOSE_SMOKE=1 to pull BusyBox")
	}
	data, err := os.ReadFile("../../testdata/smoke/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err := compose.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	o := smokeObserver{ready: make(chan struct{}, 1)}
	result := make(chan error, 1)
	go func() { result <- runner.PullMissing.Run(ctx, plan, o) }()
	select {
	case err := <-result:
		t.Fatalf("stack exited early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-o.ready:
	}
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Get("http://127.0.0.1:8080/")
	if err != nil {
		t.Error(err)
	} else {
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || string(data) != "ready\n" {
			t.Errorf("HTTP response %q: %v", data, err)
		}
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:8080")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}

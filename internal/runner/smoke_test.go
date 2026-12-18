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

type portSmokeObserver struct {
	smokeObserver
	failed chan compose.Port
}

func (o portSmokeObserver) PortError(name string, port compose.Port, err error) {
	if name == "web" && err != nil {
		o.failed <- port
	}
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
	// A failed first binding must not block guest networking or the next binding.
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	blocked := compose.Port{Host: busy.Addr().(*net.TCPAddr).Port, Guest: 80}
	plan[0].Ports = append([]compose.Port{blocked}, plan[0].Ports...)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	o := portSmokeObserver{smokeObserver{ready: make(chan struct{}, 1)}, make(chan compose.Port, 2)}
	result := make(chan error, 1)
	go func() { result <- runner.PullMissing.Run(ctx, plan, o) }()
	select {
	case err := <-result:
		t.Fatalf("stack exited early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-o.ready:
	}
	select {
	case port := <-o.failed:
		if port != blocked {
			t.Errorf("unexpected failed port %v", port)
		}
	default:
		t.Error("missing port binding error")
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

func TestContainerNameSmoke(t *testing.T) {
	if os.Getenv("GO_COMPOSE_SMOKE") != "1" {
		t.Skip("set GO_COMPOSE_SMOKE=1 to pull BusyBox")
	}
	plan, _, err := compose.Parse([]byte(`services:
  mysql:
    image: busybox:1.37
    container_name: dev-mysql
    command: [sh, -ec, 'hostname > /tmp/index.html; exec httpd -f -p 80 -h /tmp']
  client:
    image: busybox:1.37
    depends_on: [mysql]
    command:
      - sh
      - -ec
      - |
        for host in mysql dev-mysql; do
          until wget -qO- "http://$$host/" | grep -qx dev-mysql; do sleep 1; done
        done
        echo ready
`))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	o := smokeObserver{ready: make(chan struct{}, 1)}
	if err := runner.PullMissing.Run(ctx, plan, o); err != nil {
		t.Fatal(err)
	}
	select {
	case <-o.ready:
	default:
		t.Fatal("client did not verify both network names")
	}
}

func TestUlimitsSmoke(t *testing.T) {
	if os.Getenv("GO_COMPOSE_SMOKE") != "1" {
		t.Skip("set GO_COMPOSE_SMOKE=1 to pull BusyBox")
	}
	plan, _, err := compose.Parse([]byte(`services:
  client:
    image: busybox:1.37
    ulimits:
      nofile: {soft: 1024, hard: 2048}
      memlock: -1
    command: [sh, -ec, 'test "$$(ulimit -Sn)" = 1024 && test "$$(ulimit -Hn)" = 2048 && test "$$(ulimit -l)" = unlimited && echo ready']
`))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	o := smokeObserver{ready: make(chan struct{}, 1)}
	if err := runner.PullMissing.Run(ctx, plan, o); err != nil {
		t.Fatal(err)
	}
	select {
	case <-o.ready:
	default:
		t.Fatal("guest limits were not applied")
	}
}

func TestShmSizeSmoke(t *testing.T) {
	if os.Getenv("GO_COMPOSE_SMOKE") != "1" {
		t.Skip("set GO_COMPOSE_SMOKE=1 for BusyBox shared memory")
	}
	plan, _, err := compose.Parse([]byte(`services:
  client:
    image: busybox:1.37
    user: "1000:1000"
    shm_size: 16m
    command:
      - sh
      - -ec
      - |
        test "$$(id -u)" = 1000
        grep -q ' /dev/shm tmpfs ' /proc/mounts
        test "$$(df -k /dev/shm | awk 'END {print $$2}')" = 16384
        touch /dev/shm/test
        echo ready
`))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	o := smokeObserver{ready: make(chan struct{}, 1)}
	if err := runner.PullMissing.Run(ctx, plan, o); err != nil {
		t.Fatal(err)
	}
	select {
	case <-o.ready:
	default:
		t.Fatal("guest failed to verify shared memory")
	}
}

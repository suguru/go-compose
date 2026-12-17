package monitor

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"sync"
)

type Plain struct{}

func (Plain) State(name, state string) { fmt.Fprintln(os.Stderr, name, "|", state) }
func (Plain) Output(name string, stderr bool) io.Writer {
	f := os.Stdout
	if stderr {
		f = os.Stderr
	}
	return &lines{emit: func(line string) { fmt.Fprintln(f, name, "|", line) }}
}

type lines struct {
	mu   sync.Mutex
	buf  []byte
	emit func(string)
}

func (w *lines) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		part, rest, found := bytes.Cut(p, []byte{'\n'})
		w.buf = append(w.buf, part...)
		if found || len(w.buf) >= 8192 {
			w.emit(string(w.buf))
			w.buf = w.buf[:0]
		}
		p = rest
	}
	return n, nil
}
func (w *lines) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.emit(string(w.buf))
		w.buf = nil
	}
}

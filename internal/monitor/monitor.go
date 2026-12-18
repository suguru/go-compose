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
	mu     sync.Mutex
	buf    []byte
	emit   func(string)
	skipLF bool
}

func (w *lines) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		if w.skipLF {
			w.skipLF = false
			if p[0] == '\n' {
				p = p[1:]
				continue
			}
		}
		end := bytes.IndexAny(p, "\r\n")
		if end < 0 {
			w.buf = append(w.buf, p...)
			if len(w.buf) >= 8192 {
				w.emit(string(w.buf))
				w.buf = w.buf[:0]
			}
			break
		}
		w.buf = append(w.buf, p[:end]...)
		w.emit(string(w.buf))
		w.buf = w.buf[:0]
		w.skipLF = p[end] == '\r'
		p = p[end+1:]
	}
	return n, nil
}
func (w *lines) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.emit(string(w.buf))
		w.buf = nil
		w.skipLF = true
	}
}

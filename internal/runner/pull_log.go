package runner

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/docker/go-units"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

type pullLogKey struct{}

func withPullLog(ctx context.Context, out io.Writer) context.Context {
	return context.WithValue(ctx, pullLogKey{}, out)
}

// go-linux uses http.DefaultClient and go-linux-buildkit uses remote.DefaultTransport.
// Install once before requests start. Only explicitly marked requests are logged.
func init() {
	http.DefaultClient.Transport = pullTransport{http.DefaultClient.Transport}
	remote.DefaultTransport = pullTransport{remote.DefaultTransport}
}

type pullTransport struct{ next http.RoundTripper }

var registryPath = regexp.MustCompile(`^/v2/([a-zA-Z0-9._/-]+)/(manifests|blobs)/([a-zA-Z0-9._:-]+)$`)

func (t pullTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	out, _ := req.Context().Value(pullLogKey{}).(io.Writer)
	if out == nil || req.Method != http.MethodGet {
		return next.RoundTrip(req)
	}

	// Follow the original registry path, never a signed CDN URL or token query.
	orig := req
	for orig.Response != nil && orig.Response.Request != nil {
		orig = orig.Response.Request
	}
	parts := registryPath.FindStringSubmatch(orig.URL.Path)
	if parts == nil {
		return next.RoundTrip(req)
	}
	if parts[2] == "manifests" {
		if req == orig {
			fmt.Fprintf(out, "Resolving %s/%s (%s)\n", orig.URL.Host, parts[1], parts[3])
		}
		return next.RoundTrip(req)
	}
	resp, err := next.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		return resp, err
	}
	id := parts[3]
	if len(id) > 19 {
		id = id[:19]
	}
	resp.Body = &pullBody{ReadCloser: resp.Body, out: out, id: id, total: resp.ContentLength}
	return resp, nil
}

type pullBody struct {
	io.ReadCloser
	out         io.Writer
	id          string
	read, total int64
	last        time.Time
	finished    bool
}

func (b *pullBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	if b.finished || (err != nil && err != io.EOF) {
		return n, err
	}
	size := func(v int64) string { return units.BytesSize(float64(v)) }
	switch {
	case (b.read == b.total && b.total > 0) || (err == io.EOF && b.total <= 0):
		fmt.Fprintf(b.out, "Downloaded %s (%s)\n", b.id, size(b.read))
		b.finished = true
	case n > 0 && time.Since(b.last) >= time.Second:
		b.last = time.Now()
		if b.total > 0 {
			fmt.Fprintf(b.out, "Downloading %s  %s / %s (%d%%)\n", b.id, size(b.read), size(b.total), int(100*float64(b.read)/float64(b.total)))
		} else {
			fmt.Fprintf(b.out, "Downloading %s  %s\n", b.id, size(b.read))
		}
	}
	return n, err
}

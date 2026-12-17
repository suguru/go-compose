package runner

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/goccy/go-linux/oci"
)

func TestPullPolicies(t *testing.T) {
	const config = `{"architecture":"arm64","os":"linux","config":{}}`
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(config)))
	var requests atomic.Int32
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/v2/demo/manifests/latest":
			fmt.Fprintf(w, `{"schemaVersion":2,"config":{"digest":%q},"layers":[]}`, digest)
		case "/v2/demo/blobs/" + digest:
			fmt.Fprint(w, config)
		default:
			http.NotFound(w, r)
		}
	}))
	defer registry.Close()
	ref := strings.TrimPrefix(registry.URL, "http://") + "/demo"
	opts := oci.Options{CacheDir: t.TempDir()}
	for _, tc := range []struct {
		name   string
		policy PullPolicy
		calls  int32
		state  string
	}{
		{"offline miss", PullNever, 0, ""},
		{"cold", PullMissing, 2, "pulling"},
		{"warm", PullMissing, 0, "cached"},
		{"offline hit", PullNever, 0, "cached"},
		{"refresh unchanged", PullAlways, 1, "pulling"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests.Store(0)
			var state string
			image, err := tc.policy.resolve(t.Context(), ref, opts, func(s string) { state = s })
			if image != nil {
				defer image.Close()
			}
			if tc.state == "" {
				if !errors.Is(err, oci.ErrNotCached) {
					t.Fatalf("expected cache miss, got %v", err)
				}
			} else if err != nil || image == nil {
				t.Fatalf("expected image, got %v", err)
			}
			if got := requests.Load(); got != tc.calls || state != tc.state {
				t.Fatalf("got %d requests and state %q, want %d and %q", got, state, tc.calls, tc.state)
			}
		})
	}
}

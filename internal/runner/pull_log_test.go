package runner

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-linux/oci"
	"github.com/suguru/go-compose/internal/compose"
)

type pullRecorder struct {
	silent
	log strings.Builder
}

func (r *pullRecorder) Output(_ string, _ bool) io.Writer { return &r.log }

func TestServiceAndBasePullLogs(t *testing.T) {
	const config = `{"architecture":"arm64","os":"linux","rootfs":{"type":"layers","diff_ids":[]},"config":{}}`
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(config)))
	manifest := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},"layers":[]}`, digest, len(config))
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			fmt.Fprint(w, "{}")
		case "/v2/demo/manifests/latest":
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			fmt.Fprint(w, manifest)
		case "/v2/demo/blobs/" + digest:
			http.Redirect(w, r, "/signed/private?token=sensitive", http.StatusTemporaryRedirect)
		case "/signed/private":
			fmt.Fprint(w, config)
		default:
			http.NotFound(w, r)
		}
	}))
	defer reg.Close()
	ref := strings.TrimPrefix(reg.URL, "http://") + "/demo:latest"
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "Custom"), []byte("FROM "+ref+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, base := range []bool{false, true} {
		rec := new(pullRecorder)
		var img *oci.Image
		var err error
		if base {
			svc := compose.Service{Name: "app", Build: &compose.Build{Context: dir, Dockerfile: "Custom"}}
			img, err = PullAlways.buildImage(t.Context(), svc, rec, oci.Options{CacheDir: t.TempDir()})
		} else {
			img, err = PullAlways.pullImage(t.Context(), "app", ref, rec)
		}
		if err != nil {
			t.Fatalf("base=%v: %v\n%s", base, err, rec.log.String())
		}
		img.Close()
		log := rec.log.String()
		if !strings.Contains(log, "Resolving ") || !strings.Contains(log, "Downloaded "+digest[:19]) || strings.Contains(log, "signed") || strings.Contains(log, "sensitive") {
			t.Errorf("base=%v: %s", base, log)
		}
		if !base && !strings.Contains(log, "Pulled "+ref) {
			t.Error(log)
		}
	}
}

func TestPullBodyProgress(t *testing.T) {
	for _, total := range []int64{10, -1} {
		var log strings.Builder
		body := &pullBody{ReadCloser: io.NopCloser(strings.NewReader("0123456789")), total: total, id: "test", out: &log}
		if _, err := io.ReadFull(body, make([]byte, 5)); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(log.String(), "Downloading test") || strings.Contains(log.String(), "50%") != (total > 0) {
			t.Fatal(log.String())
		}
		if _, err := io.Copy(io.Discard, body); err != nil {
			t.Fatal(err)
		}
		if strings.Count(log.String(), "Downloaded test") != 1 {
			t.Fatal(log.String())
		}
	}
}

package media

import (
	"antennarr/internal/transfer"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A stream with a known length and range support can trigger a second
// download near EOF just to calculate total duration. Count what FFmpeg
// actually requests. Buffer sizes and total read-ahead vary by platform.
func TestProbeSkipsDurationSeek(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated fixtures")
	}
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	sample, err := exec.Command(binary, "-v", "error", "-stream_loop", "8", "-i", filepath.Join(dir, "720.ts"), "-c", "copy", "-f", "mpegts", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		open func(*http.Client) (*Gateway, error)
	}{{"default", NewGateway}, {"probe", NewProbeGateway}} {
		meter := transfer.New()
		var requested, tailReads atomic.Int32
		client := &http.Client{Transport: meter.Transport(rt(func(r *http.Request) (*http.Response, error) {
			requested.Add(1)
			var offset int64
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &offset); err == nil && offset > int64(len(sample)/2) {
				tailReads.Add(1)
			}
			w := httptest.NewRecorder()
			w.Header().Set("Content-Type", "video/mp2t")
			http.ServeContent(w, r, "test.ts", time.Time{}, bytes.NewReader(sample))
			rr := w.Result()
			rr.Request = r
			return rr, nil
		}), transfer.Probe)}
		g, err := tc.open(client)
		if err != nil {
			t.Fatal(err)
		}
		result := g.Probe(context.Background(), binary, "https://fixture.example/test.ts", 3*time.Second)
		g.Close()
		if !result.Success || result.Height != 720 {
			t.Fatal(result)
		}
		t.Logf("%s: %d body bytes, %d requests, %d tail reads", tc.name, meter.Snapshot().TotalBodyBytes, requested.Load(), tailReads.Load())
		if tc.name == "probe" && tailReads.Load() != 0 {
			t.Fatal("media probe fetched the end of a long input")
		}
	}
}

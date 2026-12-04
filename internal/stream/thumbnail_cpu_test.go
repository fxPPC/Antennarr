//go:build linux || darwin

package stream

import (
	"context"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestThumbnailDashboardCPU(t *testing.T) {
	if os.Getenv("ANTENNARR_TEST_THUMBNAIL_CPU") != "1" {
		t.Skip("set ANTENNARR_TEST_THUMBNAIL_CPU=1 for the dashboard CPU measurement")
	}
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Fatal("set ANTENNARR_TEST_FIXTURES to generated fixture directory")
	}
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	cpu := func() time.Duration {
		t.Helper()
		var own, workers syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &own); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &workers); err != nil {
			t.Fatal(err)
		}
		return time.Duration(own.Utime.Nano() + own.Stime.Nano() + workers.Utime.Nano() + workers.Stime.Nano())
	}
	runner := FixtureRunner(binary, dir)
	for _, mode := range []string{"closed", "open", "reloaded"} {
		t.Run(mode, func(t *testing.T) {
			var sources, captures, frames atomic.Int32
			m := NewTransport(1, 0, func(ctx context.Context, fixture string, emit func([]byte)) error {
				sources.Add(1)
				return runner(ctx, fixture, emit)
			})
			defer m.Close()
			m.EnableThumbnails(binary)
			decode := m.decodeThumbnail
			m.decodeThumbnail = func(ctx context.Context, sample []byte) ([]byte, error) {
				captures.Add(1)
				return decode(ctx, sample)
			}
			startCPU, started := cpu(), time.Now()
			out, release, err := m.Subscribe("fixture", "720")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			drained := make(chan struct{})
			go func() {
				defer close(drained)
				for range out {
					frames.Add(1)
				}
			}()
			if mode == "open" {
				m.Thumbnail("fixture", true)
			}
			var requestCount int
			for requestCount < 40 {
				time.Sleep(100 * time.Millisecond)
				requestCount++
				switch mode {
				case "open":
					_ = m.Status()
				case "reloaded":
					_ = m.Status()
					m.Thumbnail("fixture", true)
				}
			}
			still, active := m.Thumbnail("fixture", false)
			release()
			m.Close()
			<-drained
			wall, usage := time.Since(started), cpu()-startCPU
			t.Logf("dashboard=%s wall_ms=%d cpu_ms=%d cpu_percent=%.2f thumbnail_captures=%d source_connections=%d outgoing_chunks=%d",
				mode, wall.Milliseconds(), usage.Milliseconds(), 100*float64(usage)/float64(wall), captures.Load(), sources.Load(), frames.Load())
			if !active || len(still) == 0 || frames.Load() < 50 || captures.Load() != 1 || sources.Load() != 1 {
				t.Fatal("dashboard measurement did not sustain playback with one shared capture and source")
			}
		})
	}
}

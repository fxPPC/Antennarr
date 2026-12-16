package stream

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestThumbnailCaptureFollowsPromotedVideoAndSharesOneWorker(t *testing.T) {
	started := make(chan []byte, 8)
	goAhead := make(chan []byte, 8)
	m := NewTransport(2, time.Second, func(ctx context.Context, _ string, _ func([]byte)) error {
		<-ctx.Done()
		return ctx.Err()
	})
	m.decodeThumbnail = func(ctx context.Context, sample []byte) ([]byte, error) {
		started <- sample
		// Deliberately disregard cancellation until signalled. Generation
		// checking must still discard the superseded result.
		return <-goAhead, nil
	}
	defer func() {
		close(goAhead)
		m.Close()
	}()
	for _, id := range []string{"london:101", "new-york:101"} {
		_, release, err := m.Subscribe(id, id)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	picture := func(value byte) []byte {
		prefix := append([]byte{0, 0, 1, 0x65}, bytes.Repeat([]byte{value}, 150)...)
		return appendConfigPES(nil, prefix, 0)
	}
	first, second := picture('a'), picture('b')
	tables := []byte{3, 4}
	london, newYork := m.channels["london:101"], m.channels["new-york:101"]
	offer := func(c *channel, frame []byte) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.offerThumbnail(c, frame, tables)
	}
	wantStarted := func(frame []byte) {
		t.Helper()
		select {
		case b := <-started:
			if !bytes.Equal(b, append(bytes.Clone(tables), frame...)) {
				t.Fatalf("unexpected picture captured: %v", b[:min(len(b), 24)])
			}
		case <-time.After(time.Second):
			t.Fatal("decoder never started")
		}
	}
	wantIdle := func() {
		t.Helper()
		timeLimit := time.Now().Add(time.Second)
		for time.Now().Before(timeLimit) {
			m.mu.Lock()
			busy := m.thumbnailBusy
			m.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("decoder did not finish")
	}
	wantNothingStarted := func() {
		t.Helper()
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.thumbnailBusy || len(started) != 0 {
			t.Fatal("unexpected decoder work")
		}
	}

	offer(london, first)
	wantStarted(first)
	offer(newYork, first)
	if newYork.thumbnail.attempted {
		t.Fatal("another channel started a second worker")
	}
	handoff := m.thumbnailHandoff(london, "h264", false)
	handoff(second)
	goAhead <- []byte("old")
	wantIdle()
	if still, _ := m.Thumbnail(london.id, true); len(still) != 0 {
		t.Fatal("stale result was published after failover")
	}
	offer(london, first) // Old mux emitted one more complete random-access picture.
	wantNothingStarted()
	offer(london, second)
	wantStarted(second)
	goAhead <- []byte("replacement")
	wantIdle()
	for range 20 {
		offer(london, second)
		if still, active := m.Thumbnail(london.id, true); !active || string(still) != "replacement" {
			t.Fatalf("expected the same cached replacement image, got %q", still)
		}
	}
	wantNothingStarted()
	offer(newYork, first)
	wantStarted(first)
	if !m.Stop(newYork.id) {
		t.Fatal("stop failed")
	}
	goAhead <- []byte("stopped")
	wantIdle()
	if still, active := m.Thumbnail(newYork.id, true); active || len(still) != 0 {
		t.Fatal("served stopped output")
	}
	if got := m.Status().Outgoing; len(got) != 1 || got[0].ThumbnailRevision == 0 {
		t.Fatalf("invalid revision after replacement: %+v", got)
	}
}

func TestOverviewRetriesFailedThumbnailOnce(t *testing.T) {
	m := NewTransport(1, time.Second, func(ctx context.Context, _ string, _ func([]byte)) error {
		<-ctx.Done()
		return ctx.Err()
	})
	defer m.Close()
	var calls atomic.Int32
	m.decodeThumbnail = func(ctx context.Context, sample []byte) ([]byte, error) {
		calls.Add(1)
		return nil, context.DeadlineExceeded
	}
	_, release, err := m.Subscribe("live", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	offer := func() {
		m.mu.Lock()
		m.offerThumbnail(m.channels["live"], []byte("sample"), []byte("tables"))
		m.mu.Unlock()
	}
	await := func(want int32) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			m.mu.Lock()
			busy := m.thumbnailBusy
			m.mu.Unlock()
			if !busy {
				if got := calls.Load(); got != want {
					t.Fatalf("decoder ran %d times, wanted %d", got, want)
				}
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("decoder did not finish")
	}
	offer()
	await(1)
	for range 100 {
		m.Status()
		m.Thumbnail("live", false)
		offer()
	}
	await(1)
	var requests sync.WaitGroup
	for range 20 {
		requests.Go(func() { m.Thumbnail("live", true) })
	}
	requests.Wait()
	offer()
	await(2)
	m.Thumbnail("live", true)
	offer()
	await(2)
}

func TestOverviewRequestDuringThumbnailCapture(t *testing.T) {
	for _, tc := range []struct {
		name      string
		thumbnail []byte
		err       error
	}{
		{name: "retry a failure", err: context.DeadlineExceeded},
		{name: "keep a success", thumbnail: []byte("still")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sources atomic.Int32
			sourceStarted := make(chan struct{}, 2)
			m := NewTransport(1, time.Second, func(ctx context.Context, _ string, _ func([]byte)) error {
				sources.Add(1)
				sourceStarted <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			})
			defer m.Close()
			type result struct {
				thumbnail []byte
				err       error
			}
			started := make(chan struct{}, 2)
			results := make(chan result, 1)
			m.decodeThumbnail = func(ctx context.Context, _ []byte) ([]byte, error) {
				started <- struct{}{}
				select {
				case r := <-results:
					return r.thumbnail, r.err
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			_, release, err := m.Subscribe("live", "fixture")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			select {
			case <-sourceStarted:
			case <-time.After(time.Second):
				t.Fatal("source did not start")
			}

			offer := func() bool {
				m.mu.Lock()
				defer m.mu.Unlock()
				m.offerThumbnail(m.channels["live"], []byte("sample"), []byte("tables"))
				return m.thumbnailBusy
			}
			awaitStarted := func() {
				t.Helper()
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("decoder did not start")
				}
			}
			awaitFinished := func() {
				t.Helper()
				deadline := time.Now().Add(time.Second)
				for time.Now().Before(deadline) {
					m.mu.Lock()
					busy := m.thumbnailBusy
					m.mu.Unlock()
					if !busy {
						return
					}
					time.Sleep(time.Millisecond)
				}
				t.Fatal("decoder did not finish")
			}

			offer()
			awaitStarted()
			if thumbnail, active := m.Thumbnail("live", true); !active || len(thumbnail) != 0 {
				t.Fatalf("expected pending capture, got %q (active %v)", thumbnail, active)
			}
			results <- result{tc.thumbnail, tc.err}
			awaitFinished()

			if tc.err != nil {
				if !offer() {
					t.Fatal("the in-flight Overview request did not arm a retry")
				}
				awaitStarted()
				results <- result{err: context.DeadlineExceeded}
				awaitFinished()
			}
			thumbnail, active := m.Thumbnail("live", true)
			if !active || !bytes.Equal(thumbnail, tc.thumbnail) || offer() {
				t.Fatalf("expected cached result %q without further work, got %q (active %v)", tc.thumbnail, thumbnail, active)
			}
			if got := sources.Load(); got != 1 {
				t.Fatalf("ran %d sources, wanted one", got)
			}
		})
	}
}

func TestThumbnailDecodesH264HEVCAndMPEG2(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is required to decode test footage")
	}
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("set ANTENNARR_TEST_FIXTURES to generated fixture directory")
	}
	for _, codec := range []string{"h264", "hevc", "mpeg2video"} {
		t.Run(codec, func(t *testing.T) {
			var source []byte
			var err error
			switch codec {
			case "hevc":
				source, err = os.ReadFile(filepath.Join(dir, "hevc.ts"))
			case "h264":
				source, err = os.ReadFile(filepath.Join(dir, "720.ts"))
			case "mpeg2video":
				source, err = os.ReadFile(filepath.Join(dir, "mpeg2.ts"))
			}
			if err != nil {
				t.Fatal(err)
			}
			var frames transportFrames
			var sample []byte
			frames.push(source, func(frame, tables, _ []byte) {
				if len(sample) == 0 && len(tables) != 0 {
					sample = append(bytes.Clone(tables), frame...)
				}
			}, func() {})
			if len(sample) == 0 {
				t.Fatal("fixture has no decodable picture")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			image, err := decodeJPEG(ctx, "", ffmpeg, sample)
			if err != nil {
				t.Fatal(err)
			}
			dims, err := jpeg.DecodeConfig(bytes.NewReader(image))
			if err != nil || dims.Width < 2 || dims.Width > 320 || dims.Height < 2 || dims.Height > 180 {
				t.Fatalf("unexpected thumbnail size: %+v, %v", dims, err)
			}
		})
	}
}

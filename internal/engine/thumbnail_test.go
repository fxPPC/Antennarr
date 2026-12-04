package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/media"
	"antennarr/internal/stream"
)

func TestLiveThumbnailChangesAfterRealMuxHandoff(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated fixtures and FFmpeg")
	}
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	setupStandby, dropPrimary := make(chan struct{}), make(chan struct{})
	var upstreams, muxes, delivered atomic.Int32
	fixture := stream.FixtureRunner(binary, dir)
	cat := &fixtureCatalogue{candidates: []catalog.Candidate{
		{StreamID: 1, AccountID: 1, Provider: "primary", URL: "primary", Limit: 1},
		{StreamID: 2, AccountID: 2, Provider: "backup", URL: "backup", Limit: 1},
	}}
	e := &Engine{
		Catalogue: cat, Budget: budget.New(2, 2), Binary: binary, RaceSize: 2,
		Inspect: func(ctx context.Context, b []byte) (media.Info, error) {
			return media.Inspect(ctx, binary, b)
		},
	}
	var outputClock media.MuxTimeline
	e.NewOutput = func(ctx context.Context, emit func([]byte), version int) (Output, error) {
		muxes.Add(1)
		return outputClock.Remux(ctx, binary, emit, version)
	}
	e.Copy = func(ctx context.Context, source string, emit func([]byte)) error {
		var format string
		switch source {
		case "primary":
			select {
			case <-dropPrimary:
				return errors.New("fixture primary stopped")
			default:
			}
			playback, stop := context.WithCancel(ctx)
			defer stop()
			parentDone := ctx.Done()
			go func() {
				select {
				case <-parentDone:
				case <-dropPrimary:
					stop()
				case <-playback.Done():
				}
			}()
			ctx, format = playback, "720"
		case "backup":
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-setupStandby:
			}
			format = "480"
		}
		upstreams.Add(1)
		return fixture(ctx, format, emit)
	}
	mgr := stream.NewTransport(1, 0, e.Run)
	mgr.EnableThumbnails(binary)
	rows, release, err := mgr.Subscribe("london:101", "london:101")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		release()
		mgr.Close()
		_ = e.FlushMetrics(context.Background())
	}()
	go func() {
		for row := range rows {
			delivered.Add(int32(len(row) / 188))
		}
	}()
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	awaitStill := func(previous []byte) []byte {
		t.Helper()
		for {
			value, active := mgr.Thumbnail("london:101", false)
			if active && len(value) != 0 && !bytes.Equal(value, previous) {
				return value
			}
			select {
			case <-ctx.Done():
				t.Fatalf("output did not produce expected thumbnail: playback=%+v engine=%+v", mgr.Status(), e.Status())
			case <-time.After(40 * time.Millisecond):
			}
		}
	}
	first := awaitStill(nil)
	close(setupStandby)
	for {
		st := e.Status()
		if len(st) == 1 && st[0].Primary == 1 && st[0].Ghost == 2 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("backup never ready: %+v", st)
		case <-time.After(40 * time.Millisecond):
		}
	}
	before := mgr.Status().Outgoing[0].ThumbnailRevision
	packets := delivered.Load()
	close(dropPrimary)
	second := awaitStill(first)
	got := mgr.Status().Outgoing
	if len(got) != 1 || got[0].ThumbnailRevision <= before || muxes.Load() != 1 || delivered.Load() <= packets {
		t.Fatalf("replacement did not continue same mux: status=%+v count=%d packets=%d", got, muxes.Load(), delivered.Load()-packets)
	}
	for range 50 {
		if value, _ := mgr.Thumbnail("london:101", true); !bytes.Equal(value, second) {
			t.Fatal("dashboard opening changed cached image")
		}
	}
	if upstreams.Load() != 2 {
		t.Fatalf("expected only the primary and backup source connections, saw %d", upstreams.Load())
	}
}

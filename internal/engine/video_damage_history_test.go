package engine

import (
	"antennarr/internal/media"
	"context"
	"sync"
	"testing"
	"time"
)

func TestVideoDamageRequiresSeparateRecentWindows(t *testing.T) {
	var d videoDamageHistory
	now := time.Now()
	first := videoWindow{100, 400}
	if d.confirm(first, now) || d.confirm(first, now.Add(9*time.Second)) {
		t.Fatal("one affected sample counted twice")
	}
	if d.confirm(videoWindow{300, 500}, now.Add(17*time.Second)) {
		t.Fatal("an overlapping replay counted as independent evidence")
	}
	if !d.confirm(videoWindow{400, 600}, now.Add(95*time.Second)) {
		t.Fatal("two independently affected samples were missed")
	}
	if d.confirm(videoWindow{800, 1000}, now.Add(5*time.Minute)) {
		t.Fatal("an expired observation condemned a later source moment")
	}
}

func TestVideoDamageVariesSamplingAndExpiresFollowup(t *testing.T) {
	var d videoDamageHistory
	now := time.Now()
	check := func(low, high time.Duration) {
		t.Helper()
		d.schedule(now)
		delay := d.next.Sub(now)
		if delay < low || delay >= high {
			t.Fatalf("outside observation bounds: %s", delay)
		}
	}
	check(18*time.Second, 30*time.Second)
	d.confirm(videoWindow{10, 20}, now)
	check(6*time.Second, 10*time.Second)
	now = now.Add(5 * time.Minute)
	check(18*time.Second, 30*time.Second)
	if !d.first.IsZero() {
		t.Fatal("a single affected picture left the feed on fast checks")
	}
}

func TestVideoDamageNeedsAStandby(t *testing.T) {
	e := &Engine{Binary: "unused"}
	f := &feed{ready: true, info: media.Info{Codec: "h264"}, ctx: context.Background()}
	var wg sync.WaitGroup
	e.checkVideo(f, time.Now(), &wg, nil, false)
	wg.Wait()
	if !f.videoDamage.next.IsZero() {
		t.Fatal("a lone primary was scheduled for optional damage inspection")
	}
}

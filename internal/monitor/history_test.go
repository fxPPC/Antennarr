package monitor

import (
	"context"
	"testing"
	"time"

	"antennarr/internal/activity"
	"antennarr/internal/engine"
	"antennarr/internal/roster"
	"antennarr/internal/stream"
)

func TestRecentViewersSampledIndependentlyOfDatabase(t *testing.T) {
	m := stream.New(1, time.Minute, nil)
	defer m.Close()
	c := Collector{at: time.Now(), Playback: m.Status, RecentViewers: m.RecentViewers, Live: func() []engine.Status { return nil },
		Work: func() activity.Snapshot { return activity.Snapshot{} }, Checker: func() roster.CheckerState { return roster.CheckerState{} }}
	before, err := c.Snapshot(context.Background())
	if err != nil || len(before.RecentViewers) != 0 {
		t.Fatal("unexpected initial history")
	}
	m.RecordRejection("station", "hdhr", "tuner_unavailable", 250*time.Millisecond)
	after, err := c.Snapshot(context.Background())
	if err != nil || len(after.RecentViewers) != 1 || after.RecentViewers[0].Channel != "station" || len(before.RecentViewers) != 0 {
		t.Fatal("stale or shared readout", after.RecentViewers)
	}
}

// Package monitor assembles safe dashboard data through read-only boundaries.
// It never schedules checks, opens streams, or writes to the catalogue.
package monitor

import (
	"antennarr/internal/activity"
	"antennarr/internal/catalog"
	"antennarr/internal/engine"
	"antennarr/internal/guide"
	"antennarr/internal/roster"
	"antennarr/internal/stream"
	"antennarr/internal/transfer"
	"context"
	"log/slog"
	"sync"
	"time"
)

type Snapshot struct {
	RecentViewers  []stream.ViewerEvent   `json:"recent_viewers"`
	PlaybackTotals *engine.PlaybackTotals `json:"playback_totals,omitempty"`
	Transfers      *transfer.Snapshot     `json:"upstream_transfers,omitempty"`
	GuideBandwidth *guide.Bandwidth       `json:"guide_bandwidth,omitempty"`

	DatabaseError string                 `json:"database_error,omitempty"`
	Collected     int64                  `json:"collected"`
	Database      catalog.MonitorSummary `json:"database"`
	Playback      stream.Status          `json:"playback"`
	Live          []engine.Status        `json:"live"`
	Work          activity.Snapshot      `json:"work"`
	Checker       roster.CheckerState    `json:"checker"`
}
type Collector struct {
	RecentViewers  func() []stream.ViewerEvent
	PlaybackMeter  *engine.PlaybackMeter
	Transfers      *transfer.Meter
	GuideBandwidth func() guide.Bandwidth

	Store      *catalog.Store
	Playback   func() stream.Status
	Live       func() []engine.Status
	Work       func() activity.Snapshot
	Checker    func() roster.CheckerState
	mu         sync.Mutex
	cached     catalog.MonitorSummary
	at         time.Time
	refreshing bool
	lastError  string
}

func (c *Collector) Snapshot(ctx context.Context) (Snapshot, error) {
	c.mu.Lock()
	if c.cached.Channels == nil {
		c.cached.Channels = map[string]string{}
	}
	if time.Since(c.at) > 5*time.Second && !c.refreshing {
		c.refreshing = true
		if c.cached.Collected == 0 {
			c.lastError = "Statistics loading; live activity remains available"
		}
		// A slow catalogue must not delay live playback/status responses. At most
		// one bounded read runs per collector, and completed counts replace atomically.
		go c.refresh()
	}
	db := c.cached
	dbError := c.lastError
	c.mu.Unlock()
	var playbackTotals *engine.PlaybackTotals
	if c.PlaybackMeter != nil {
		totals := c.PlaybackMeter.Snapshot()
		playbackTotals = &totals
	}
	var transfers *transfer.Snapshot
	if c.Transfers != nil {
		totals := c.Transfers.Snapshot()
		transfers = &totals
	}
	var bandwidth *guide.Bandwidth
	if c.GuideBandwidth != nil {
		usage := c.GuideBandwidth()
		bandwidth = &usage
	}
	viewers := []stream.ViewerEvent{}
	if c.RecentViewers != nil {
		viewers = c.RecentViewers()
	}
	return Snapshot{RecentViewers: viewers, PlaybackTotals: playbackTotals, Transfers: transfers, GuideBandwidth: bandwidth, DatabaseError: dbError, Collected: time.Now().Unix(), Database: db, Playback: c.Playback(), Live: c.Live(), Work: c.Work(), Checker: c.Checker()}, nil
}

func (c *Collector) refresh() {
	v, e := c.Store.ReadMonitor(context.Background())
	c.mu.Lock()
	defer c.mu.Unlock()
	if e != nil {
		c.lastError = "Catalogue summary delayed; showing last available counts"
		slog.Warn("status catalogue query failed", "error", e, "cached", c.cached.Collected > 0)
	} else {
		c.cached = v
		c.lastError = ""
	}
	c.at = time.Now()
	c.refreshing = false
}

package stream

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestViewerHistoryBoundedRedactedAndNewestFirst(t *testing.T) {
	m := waitManager(1)
	defer m.Close()
	for i := range 40 {
		m.RecordRejection(fmt.Sprintf("station-%d", i), "m3u", "tuner_unavailable", time.Duration(i)*time.Millisecond)
	}
	rows := m.RecentViewers()
	if len(rows) != 32 {
		t.Fatal("wrong bound", len(rows))
	}
	for i, r := range rows {
		if r.Channel != fmt.Sprintf("station-%d", 39-i) || r.AdmissionWaitMS != int64(39-i) || r.At.Location() != time.UTC || r.FirstByteMS != -1 || r.ViewerID != 0 {
			t.Fatalf("row %d: %+v", i, r)
		}
	}
	rows[0].Channel = "mutated"
	if m.RecentViewers()[0].Channel != "station-39" {
		t.Fatal("shared history storage")
	}
	const raw = "https://secret.invalid/path?secret"
	m.RecordRejection(raw, raw, raw, time.Millisecond)
	v := attach(t, m, "a")
	v.Release()
	v.Join = raw
	v.RecordEnd(ViewerEvent{Kind: raw, Channel: raw, Route: raw, Reason: raw, StreamReason: raw})
	rows = m.RecentViewers()
	rawJSON, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(rawJSON), "secret") || rows[0].Channel != "redacted" || rows[0].Kind != "ended" || rows[1].Kind != "rejected" {
		t.Fatal("unsafe event history")
	}
	statusJSON, err := json.Marshal(m.Status())
	if err != nil || strings.Contains(string(statusJSON), "station-") || strings.Contains(string(statusJSON), "recent_viewers") {
		t.Fatal("history leaked to status")
	}
}

func TestViewerHistoryConcurrentReadersAndWriters(t *testing.T) {
	m := waitManager(1)
	defer m.Close()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 32 {
				m.RecordRejection("a", "hdhr", "tuner_unavailable", 0)
				if rows := m.RecentViewers(); len(rows) == 0 || len(rows) > 32 || rows[0].Reason != "tuner_unavailable" {
					t.Error("invalid concurrent snapshot")
				}
			}
		})
	}
	wg.Wait()
	if len(m.RecentViewers()) != 32 {
		t.Fatal("wrong event bound")
	}
}

package guide

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func (t *guideTraffic) charge(now time.Time, n int64) {
	t.chargeFeed(now, n, feedKey{id: "fixture", kind: "bulk"})
}

func TestGuideCapacityExpiry(t *testing.T) {
	var traffic guideTraffic
	start := time.Unix(3600+59, 0)
	traffic.charge(start, 100_000_000)
	traffic.charge(start.Add(time.Minute), 380_000_000)
	traffic.charge(start.Add(3*time.Minute), 15_000_000)
	now := start.Add(5 * time.Minute)
	first := start.Add(time.Hour + time.Second)
	for _, tc := range []struct {
		bulk bool
		need int64
		want time.Time
	}{
		{false, 5_000_000, now},
		{true, 1, first},
		{true, 85_000_000, first},
		{true, 85_000_001, first.Add(time.Minute)},
		{false, hourlyBytes, first.Add(3 * time.Minute)},
		{true, hourlyBytes, time.Time{}},
	} {
		got := traffic.availableAt(now, tc.bulk, tc.need)
		if !got.Equal(tc.want) {
			t.Fatalf("bulk=%t need=%d: got %v, want %v", tc.bulk, tc.need, got, tc.want)
		}
		if !got.IsZero() && traffic.remaining(got, tc.bulk) < tc.need {
			t.Fatal("scheduled before capacity became available")
		}
	}
}

func TestGuideBusiestFeedsExpireWithAllowance(t *testing.T) {
	var traffic guideTraffic
	start := time.Unix(7200, 0)
	for i := 1; i <= 7; i++ {
		traffic.chargeFeed(start, int64(i), feedKey{id: fmt.Sprint(i), kind: "bulk"})
	}
	next := start.Add(time.Minute)
	traffic.chargeFeed(next, 30, feedKey{id: "1", kind: "bulk"})
	traffic.chargeFeed(next, 7, feedKey{id: "2a", kind: "station"})
	snapshot := traffic.snapshot(next)
	if snapshot.UsedBytes != 65 || snapshot.RemainingBytes != hourlyBytes-65 || len(snapshot.TopFeeds) != 5 {
		t.Fatal("incorrect totals or ranking size", snapshot)
	}
	for i, id := range []string{"1", "2a", "7", "6", "5"} {
		if snapshot.TopFeeds[i].FeedID != id {
			t.Fatal("unstable ranking", snapshot.TopFeeds)
		}
	}
	if snapshot.TopFeeds[0].ReceivedBytes != 31 || snapshot.TopFeeds[1].Kind != "station" {
		t.Fatal("lost feed aggregation or kind", snapshot.TopFeeds)
	}
	after := traffic.snapshot(next.Add(time.Hour))
	if after.UsedBytes != 37 || len(after.TopFeeds) != 2 || after.TopFeeds[0].ReceivedBytes != 30 {
		t.Fatal("expired data remained in feed totals", after)
	}
	idle := traffic.snapshot(next.Add(61 * time.Minute))
	if idle.UsedBytes != 0 || idle.TopFeeds == nil || len(idle.TopFeeds) != 0 {
		t.Fatal("idle display was not empty", idle)
	}
}

func TestGuideBandwidthUsesLogIdentity(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	const body = `<tv><channel id="one"><display-name>One</display-name></channel></tv>`
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		return guideResponse(r, http.StatusOK, body), nil
	})}
	s := &Service{client: client}
	job := &job{url: "https://private.example/guide?token=secret"}
	run := &refreshRun{now: time.Now().Unix()}
	if _, _, _, err := s.readBulk(context.Background(), run, job); err != nil {
		t.Fatal(err)
	}
	var entry FeedUsage
	if err := json.Unmarshal(log.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	usage := s.Bandwidth()
	if len(usage.TopFeeds) != 1 || usage.TopFeeds[0] != entry || entry.ReceivedBytes != int64(len(body)) || len(entry.FeedID) != 24 {
		t.Fatal("dashboard and transfer record differ", usage, entry)
	}
	encoded, err := json.Marshal(usage)
	if err != nil || bytes.Contains(encoded, []byte("private.example")) || bytes.Contains(encoded, []byte("secret")) {
		t.Fatal("unsafe guide snapshot")
	}
}

func TestGuideConcurrentChargesAndSnapshots(t *testing.T) {
	var traffic guideTraffic
	now := time.Now()
	var group sync.WaitGroup
	group.Go(func() {
		for i := range maxMinuteFeeds + 5 {
			traffic.chargeFeed(now, 1, feedKey{id: fmt.Sprint(i), kind: "bulk"})
		}
	})
	for range 100 {
		view := traffic.snapshot(now)
		if view.RemainingBytes+view.UsedBytes != hourlyBytes {
			t.Fatal("inconsistent snapshot")
		}
	}
	group.Wait()
	if traffic.snapshot(now).UsedBytes != maxMinuteFeeds+5 || len(traffic.bucket(now.Unix()/60).feeds) != maxMinuteFeeds {
		t.Fatal("feed limit must bound memory and preserve the full charge")
	}
}

// Pause the parser after delivering the response bytes but before EOF.
type guideFinalRead func() error

func (read guideFinalRead) Read([]byte) (int, error) { return 0, read() }

func TestGuideBandwidthDuringTransfer(t *testing.T) {
	const body = `<tv><channel id="one"><display-name>One</display-name></channel></tv>`
	for _, interrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupt=%t", interrupt), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ready := make(chan struct{})
			finish := make(chan struct{})
			end := guideFinalRead(func() error {
				close(ready)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-finish:
					return io.EOF
				}
			})
			s := &Service{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				resp := guideResponse(r, http.StatusOK, "")
				resp.Body = io.NopCloser(io.MultiReader(strings.NewReader(body), end))
				return resp, nil
			})}}
			done := make(chan error, 1)
			go func() {
				run := &refreshRun{now: time.Now().Unix()}
				_, _, _, err := s.readBulk(ctx, run, &job{url: "https://fixture.example/guide"})
				done <- err
			}()
			select {
			case <-ready:
			case err := <-done:
				t.Fatal("no progress available", err)
			case <-time.After(3 * time.Second):
				t.Fatal("guide download timed out")
			}
			live := s.Bandwidth()
			if live.UsedBytes != int64(len(body)) || live.RemainingBytes != hourlyBytes-live.UsedBytes ||
				len(live.TopFeeds) != 1 || live.TopFeeds[0].ReceivedBytes != live.UsedBytes {
				t.Fatal("incorrect live progress", live)
			}
			if s.traffic.remaining(time.Now(), false) != hourlyBytes {
				t.Fatal("unfinished transfer charged to admission")
			}
			if interrupt {
				cancel()
			} else {
				close(finish)
			}
			if err := <-done; (err != nil) != interrupt {
				t.Fatal("unexpected transfer outcome", err)
			}
			final := s.Bandwidth()
			if final.UsedBytes != live.UsedBytes || len(final.TopFeeds) != 1 || final.TopFeeds[0] != live.TopFeeds[0] ||
				s.traffic.remaining(time.Now(), false) != live.RemainingBytes {
				t.Fatal("charge lost or counted twice", live, final)
			}
		})
	}
}

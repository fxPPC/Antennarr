package guide

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"antennarr/internal/catalog"
)

func TestGuideRollingWindow(t *testing.T) {
	var traffic guideTraffic
	start := time.Unix(3600+59, 0)
	traffic.charge(start, hourlyBytes-stationReserve)
	traffic.charge(start.Add(2*time.Second), 123)
	if traffic.remaining(start.Add(time.Hour), true) != 0 || traffic.remaining(start.Add(time.Hour), false) != stationReserve-123 {
		t.Fatal("early expiry or no capacity for station lookups")
	}
	later := start.Add(time.Hour + time.Second)
	if got := traffic.remaining(later, false); got != hourlyBytes-123 {
		t.Fatal("minute boundary reset unrelated traffic", got)
	}
	traffic.charge(later, 10)
	if got := traffic.remaining(later.Add(time.Minute), false); got != hourlyBytes-10 {
		t.Fatal("ring slot retained an expired charge", got)
	}
}

func TestGuideBudgetAcrossPasses(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	calls := 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		return guideResponse(r, 200, "<tv><channel id=\"never-publish\"/></tv>"), nil
	})}
	s := &Service{client: client}
	s.traffic.charge(time.Now(), hourlyBytes-stationReserve-9)
	j := &job{url: "https://private.example/feed?token=secret"}
	// Simulate an unexpectedly growing feed with a small previous response.
	s.bulk.observe(bulkIdentity(j), 8, nil)
	for _, force := range []bool{false, true, false} {
		run := &refreshRun{now: time.Now().Unix(), force: force}
		stations, _, _, err := s.readBulk(context.Background(), run, j)
		if !errors.Is(err, errGuideBacklog) || stations != nil || len(s.bulk.entries) != 0 {
			t.Fatal("capped feed published or marked failed", err)
		}
	}
	if calls != 1 || s.traffic.remaining(time.Now(), false) != stationReserve {
		t.Fatal("new pass bypassed limit", calls)
	}
	var entry struct {
		Feed    string `json:"feed_id"`
		Bytes   int    `json:"received_bytes"`
		Limited bool
	}
	if json.Unmarshal(log.Bytes(), &entry) != nil || len(entry.Feed) != 24 || entry.Bytes != 9 || !entry.Limited || strings.Contains(log.String(), "private.example") || strings.Contains(log.String(), "secret") {
		t.Fatal("invalid feed accounting or unsafe log fields")
	}
}

func TestFallbackSharesGuideAllowance(t *testing.T) {
	limit := &transferLimit{remaining: 10}
	total := int64(0)
	ctx := context.WithValue(withGuideBytes(context.Background(), &total), limitKey{}, limit)
	for _, body := range []string{"123456", "78901234"} {
		response := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
		countGuideBody(ctx, response)
		_, err := io.ReadAll(response.Body)
		if body == "123456" && err != nil || body != "123456" && !errors.Is(err, errGuideBacklog) {
			t.Fatal("fallback did not share allowance", err)
		}
	}
	if !limit.exhausted || total != 10 {
		t.Fatal("incorrect charge", total)
	}
}

func TestCoverageOrderAndCacheLifetime(t *testing.T) {
	now := time.Now()
	run := &refreshRun{now: now.Unix(), in: inputs{channels: map[string]*channelInput{}}}
	for _, item := range []struct {
		id    string
		hours int64
	}{{"deep", 48}, {"tomorrow", 24}, {"gap", 0}} {
		c := &channelInput{}
		c.old.Schedule = []Programme{{Start: run.now, Stop: run.now + item.hours*3600}}
		run.in.channels[item.id] = c
		run.in.jobs = append(run.in.jobs, &job{url: "https://fixture.example/" + item.id, targets: map[string]bool{item.id: true}})
	}
	run.prioritiseBulk(nil)
	for i, j := range run.in.jobs {
		if j.priority != 2-i {
			t.Fatal("unexpected coverage order", i, j.priority)
		}
	}
	requests := 0
	s := &Service{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		requests++
		return guideResponse(r, 404, ""), nil
	})}}
	for _, j := range run.in.jobs {
		s.bulk.put(bulkIdentity(j), bulkResult{due: now.Add(coveredFreshFor - 3*time.Hour)}, now)
		_, _, reused, _ := s.readBulk(context.Background(), run, j)
		if reused != (j.priority == 0) {
			t.Fatal("incorrect reuse", j.priority)
		}
	}
	if requests != 2 {
		t.Fatal("unexpected fetch count", requests)
	}
}

func TestInterruptedGuideChargesConsumedBytes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	s := &Service{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		resp := guideResponse(r, http.StatusOK, "")
		resp.Body = reader
		resp.ContentLength = -1
		return resp, nil
	})}}
	j := &job{url: "https://fixture.example/guide"}
	run := &refreshRun{now: time.Now().Unix()}
	done := make(chan error, 1)
	go func() {
		_, _, _, err := s.readBulk(ctx, run, j)
		done <- err
	}()
	const prefix = "<tv><channel"
	if _, err := io.WriteString(writer, prefix); err != nil {
		t.Fatal(err)
	}
	cancel()
	writer.CloseWithError(context.Canceled)
	if err := <-done; err == nil || len(s.bulk.entries) != 0 {
		t.Fatal("interrupted feed cached", err)
	}
	if consumed := hourlyBytes - s.traffic.remaining(time.Now(), false); consumed != int64(len(prefix)) {
		t.Fatal("interruption lost partial transfer", consumed)
	}
}

func TestStationReservePrioritisesNearGaps(t *testing.T) {
	now := time.Now()
	s := &Service{}
	run := &refreshRun{now: now.Unix(), in: inputs{channels: map[string]*channelInput{}}}
	for _, id := range []string{"gap", "covered", "recent"} {
		c := &channelInput{ch: catalog.Channel{ID: id, ProfileID: "primary"}, short: []catalog.GuideRoster{{ChannelID: id, Account: 10, StreamNumber: "7", Limit: 1}}}
		c.old.ShortChecked = run.now - 4*60
		if id == "recent" {
			c.old.ShortChecked = run.now - 60
		}
		if id == "covered" {
			c.old.Schedule = []Programme{{Start: run.now, Stop: run.now + 2*daySeconds}}
		}
		run.in.channels[id] = c
	}
	s.addShortJobs(run)
	if len(run.in.jobs) != 0 {
		t.Fatal("unexpected early lookup with bulk capacity")
	}
	s.traffic.charge(now, hourlyBytes-stationReserve)
	s.addShortJobs(run)
	if len(run.in.jobs) != 1 || !run.in.jobs[0].targets["gap"] {
		t.Fatal("station reserve missed the eligible gap")
	}
}

package guide

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestRefreshLogsCategoriseFailuresWithoutCredentialsOrWarningFlood(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	run := &refreshRun{}
	private := errors.New("https://subscriber:fixture-password@private.example/xmltv?token=fixture-token")
	for _, err := range []error{guideHTTPStatus(401), guideHTTPStatus(429), errXMLTVBytes, context.DeadlineExceeded, private} {
		run.recordAttempt(&job{}, err)
	}
	now := time.Now()
	s := &Service{}
	s.logRefresh(run, errNoReadableGuide, now)
	s.logRefresh(run, errNoReadableGuide, now.Add(time.Second))
	s.logRefresh(&refreshRun{successes: 1}, nil, now.Add(2*time.Second))
	s.logRefresh(nil, private, now.Add(3*time.Second))
	s.logRefresh(nil, context.Canceled, now.Add(4*time.Second))
	text := log.String()
	for _, secret := range []string{"fixture-password", "fixture-token", "private.example", "subscriber:"} {
		if strings.Contains(text, secret) {
			t.Fatal("private source details appeared in log")
		}
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected five structured records, got %d", len(lines))
	}
	want := []string{"WARN", "DEBUG", "INFO", "WARN", "DEBUG"}
	for i, line := range lines {
		var event struct {
			Level    string
			Outcome  string
			Failures map[string]int
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil || event.Level != want[i] {
			t.Fatalf("record %d: %v %v", i, event, err)
		}
		if i == 0 {
			for _, cause := range []string{"http_401", "http_429", "feed_limit", "timeout", "source_error"} {
				if event.Failures[cause] != 1 {
					t.Fatal(event)
				}
			}
		}
	}
}

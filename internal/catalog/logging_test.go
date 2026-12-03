package catalog

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestPlaybackEventsLogWithoutSourceCredentials(t *testing.T) {
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	var b bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, nil)))
	s.Event("failover", "channel-1", 42, "https://provider.example/live/user/fixture-password/1.ts")
	s.Event("source_failure", "channel-1", 42, "fixture-password")
	log := b.String()
	if !strings.Contains(log, "live backup promoted") || !strings.Contains(log, "playback source failed") || strings.Contains(log, "fixture-password") || strings.Contains(log, "provider.example") {
		t.Fatal("missing or unsafe event log")
	}
}

func TestPlaybackEventsLogAttemptRoles(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var b bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, &slog.HandlerOptions{Level: slog.LevelDebug})))
	for _, role := range []string{"startup candidate", "standby candidate", "primary replacement candidate", "standby", "primary"} {
		for _, kind := range []string{"source_failure", "source_released"} {
			b.Reset()
			store.Event(kind, "channel", 42, role+": source stopped")
			if !strings.Contains(b.String(), `"role":"`+role+`"`) {
				t.Errorf("%s: %s", kind, b.String())
			}
		}
	}
}

package catalog

import (
	"antennarr/internal/media"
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
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, &slog.HandlerOptions{Level: slog.LevelDebug})))
	s.Event("failover", "channel-1", 42, "https://provider.example/live/user/fixture-password/1.ts")
	s.Event("source_failure", "channel-1", 42, "fixture-password")
	log := b.String()
	if !strings.Contains(log, "live backup promoted") || !strings.Contains(log, "playback source failed") || strings.Contains(log, "fixture-password") || strings.Contains(log, "provider.example") {
		t.Fatal("missing or unsafe event log")
	}
	if !strings.Contains(log, `"channel_id":"channel-1"`) {
		t.Fatal("ordinary channel key missing")
	}
	const imported = "https://provider.example/channel?token=fixture-password"
	for _, kind := range []string{"failover", "source_failure", "source_released", "output_recovery"} {
		b.Reset()
		s.Event(kind, imported, 42, "standby: fixture-password")
		if !strings.Contains(b.String(), `"channel_id":"redacted"`) || strings.Contains(b.String(), "fixture-password") || strings.Contains(b.String(), "provider.example") {
			t.Errorf("missing or unsafe %s channel log", kind)
		}
	}
	var n int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM events WHERE channel_id=?", imported).Scan(&n); err != nil || n != 4 {
		t.Fatal("redaction altered channel history", n, err)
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
	store.Event("source_failure", "channel", 42, "primary: "+media.ClockVideoPresentation)
	if !strings.Contains(b.String(), `"failure_kind":"clock_drift"`) || !strings.Contains(b.String(), `"role":"primary"`) {
		t.Fatal("presentation fault lost its clock classification or source role")
	}
	b.Reset()
	store.Event("source_failure", "channel", 42, "primary: "+media.VideoDecodeDamage)
	if !strings.Contains(b.String(), `"failure_kind":"video_invalid"`) || !strings.Contains(b.String(), `"role":"primary"`) {
		t.Fatal("decoder damage lost its separate video classification")
	}
	b.Reset()
	store.Event("source_failure", "channel", 42, "primary: "+media.VideoLoop)
	if !strings.Contains(b.String(), `"failure_kind":"video_loop"`) || !strings.Contains(b.String(), `"role":"primary"`) {
		t.Fatal("video loop lost its classification or source role")
	}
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

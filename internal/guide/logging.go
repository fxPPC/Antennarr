package guide

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"
)

// Group provider failures without passing request errors, URLs, or account
// details to the logger. One pass may read several feeds for the same station.
func guideFailureClass(err error) string {
	var status guideHTTPStatus
	switch {
	case errors.As(err, &status):
		return "http_" + strconv.Itoa(int(status))
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errXMLTVBytes), errors.Is(err, errXMLTVPrograms),
		errors.Is(err, errXMLTVStations), errors.Is(err, errXMLTVSchedule):
		return "feed_limit"
	default:
		return "source_error"
	}
}

func (s *Service) logRefresh(run *refreshRun, result error, now time.Time) {
	if errors.Is(result, context.Canceled) {
		slog.Debug("guide refresh interrupted")
		return
	}
	state := "finished"
	level := slog.LevelDebug
	if result != nil {
		state = "catalogue_error"
		level = slog.LevelWarn
		if errors.Is(result, errNoReadableGuide) {
			state = "sources_unavailable"
		}
	} else if run != nil && run.failures > 0 {
		state = "partial"
	}

	s.mu.Lock()
	if level == slog.LevelWarn {
		if state == s.lastGuideWarning && now.Sub(s.lastGuideWarningAt) < 15*time.Minute {
			level = slog.LevelDebug
		} else {
			s.lastGuideWarning, s.lastGuideWarningAt = state, now
		}
	} else if s.lastGuideWarning != "" && run != nil && run.successes > 0 {
		s.lastGuideWarning = ""
		level = slog.LevelInfo
	}
	s.mu.Unlock()
	attrs := []any{"outcome", state}
	if run != nil {
		attrs = append(attrs, "sources_read", run.successes, "sources_failed", run.failures,
			"deferred", run.deferred, "more_pending", run.backlog)
		if len(run.failureClasses) != 0 {
			attrs = append(attrs, "failures", run.failureClasses)
		}
	}
	slog.Log(context.Background(), level, "guide refresh", attrs...)
}

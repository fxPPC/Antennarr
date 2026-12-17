package guide

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"
)

// Group provider failures without passing request errors, URLs, or account
// details to the logger. One pass may read several feeds for the same station.
func guideFailureClass(err error) string {
	var status guideHTTPStatus
	var limit xmltvLimit
	switch {
	case errors.As(err, &status):
		return "http_" + strconv.Itoa(int(status))
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &limit):
		return "feed_limit"
	case errors.Is(err, errGuideTransport):
		return "transport_error"
	case errors.Is(err, errGuideParse):
		return "parse_error"
	case errors.Is(err, errInvalidGuideResponse):
		return "invalid_response"
	default:
		return "source_error"
	}
}

func (s *Service) logRefresh(run *refreshRun, result error, now time.Time) {
	if errors.Is(result, context.Canceled) {
		if run == nil {
			slog.Debug("guide refresh interrupted")
		} else {
			slog.Debug("guide refresh interrupted", "received_bytes", run.receivedBytes)
		}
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
		attrs = append(attrs, "sources_read", run.successes, "sources_failed", run.failures, "bulk_sources_reused", run.reused, "received_bytes", run.receivedBytes,
			"deferred", run.deferred, "more_pending", run.backlog)
		if len(run.failureClasses) != 0 {
			attrs = append(attrs, "failures", run.failureClasses)
		}
	}
	slog.Log(context.Background(), level, "guide refresh", attrs...)
}

var errGuideTransport = errors.New("guide transfer failed")
var errGuideParse = errors.New("guide data could not be parsed")

type guideBytesKey struct{}

func withGuideBytes(ctx context.Context, total *int64) context.Context {
	return context.WithValue(ctx, guideBytesKey{}, total)
}

type guideBody struct {
	io.ReadCloser
	total *int64
	limit *transferLimit
}

// Count only response bytes the parser consumes. No body, credentials or URLs
// are retained. Each refresh reads one body at a time, including fallback attempts.
func (b guideBody) Read(p []byte) (int, error) {
	if b.limit != nil {
		if b.limit.remaining == 0 {
			b.limit.exhausted = true
			return 0, errGuideBacklog
		}
		p = p[:min(int64(len(p)), b.limit.remaining)]
	}
	n, err := b.ReadCloser.Read(p)
	if b.limit != nil {
		b.limit.remaining -= int64(n)
		b.limit.received.Add(int64(n))
	}
	if b.total != nil {
		*b.total += min(int64(n), math.MaxInt64-*b.total)
	}
	if err != nil && err != io.EOF {
		return n, errors.Join(errGuideTransport, err)
	}
	return n, err
}
func countGuideBody(ctx context.Context, resp *http.Response) {
	total, _ := ctx.Value(guideBytesKey{}).(*int64)
	limit, _ := ctx.Value(limitKey{}).(*transferLimit)
	resp.Body = guideBody{resp.Body, total, limit}
}

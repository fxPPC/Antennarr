package tuner

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"antennarr/internal/stream"
)

func viewerRoute(r *http.Request) string {
	if r.PathValue("id") != "" {
		return "m3u"
	}
	return "hdhr"
}

// Report from the HTTP boundary as well as the shared controller. A healthy
// output does not establish that any individual player received it. Never log
// addresses, request parameters, headers, or arbitrary I/O errors.
func serveViewer(w http.ResponseWriter, r *http.Request, channel string, viewer *stream.Subscription) {
	started := time.Now()
	route := viewerRoute(r)
	log := slog.With("channel_id", stream.LogChannelID(channel), "viewer_id", viewer.ID, "route", route, "join", viewer.Join, "admission_wait_ms", viewer.AdmissionWait.Milliseconds())
	var last time.Time
	var maxGap time.Duration
	var sent int64
	firstMS := int64(-1)
	reason := "channel_closed"
	defer func() {
		ended := time.Now()
		// Release before logging. The manager may have already freed this
		// slot after a disconnect or queue overflow.
		var streamReason string
		if end := viewer.Release(); end != "" {
			if reason == "channel_closed" {
				reason = end
			} else if reason != end {
				streamReason = end
				log = log.With("stream_reason", end)
			}
		}
		level := slog.LevelWarn
		switch reason {
		case "request_cancelled", "channel_stopped", "cancelled":
			level = slog.LevelInfo
		}
		// maxGap misses a final stall if no later flush ever succeeds.
		lastAgeMS := int64(-1)
		if !last.IsZero() {
			lastAgeMS = ended.Sub(last).Milliseconds()
		}
		peakBytes, peakChunks := viewer.QueuePeaks()
		viewer.RecordEnd(stream.ViewerEvent{
			Channel: channel, Route: route, Reason: reason, StreamReason: streamReason,
			PeakQueuedBytes: peakBytes, PeakQueuedChunks: peakChunks,
			DurationMS: ended.Sub(started).Milliseconds(), FirstByteMS: firstMS,
			BytesFlushed: sent, MaxFlushGapMS: maxGap.Milliseconds(), LastFlushAgeMS: lastAgeMS,
		})
		log.Log(r.Context(), level, "tuner viewer ended", "reason", reason,
			"peak_queued_bytes", peakBytes, "peak_queued_chunks", peakChunks,
			"duration_ms", ended.Sub(started).Milliseconds(), "first_byte_ms", firstMS,
			"bytes_flushed", sent, "max_flush_gap_ms", maxGap.Milliseconds(), "last_flush_age_ms", lastAgeMS)
	}()
	log.Debug("tuner viewer attached")
	rc := http.NewResponseController(w)
	// Do not commit a successful response until there is media to send.
	startup := time.NewTimer(30 * time.Second)
	defer startup.Stop()
	waiting := startup.C
	for {
		select {
		case <-r.Context().Done():
			reason = "request_cancelled"
			return
		case <-waiting:
			reason = "startup_timeout"
			http.Error(w, "Media startup timeout", http.StatusGatewayTimeout)
			return
		case data, ok := <-viewer.Data:
			if r.Context().Err() != nil {
				reason = "request_cancelled"
				return
			}
			if !ok {
				if sent == 0 {
					http.Error(w, "Media unavailable", http.StatusBadGateway)
				}
				return
			}
			if len(data) == 0 {
				continue
			}
			if waiting != nil {
				startup.Stop()
				waiting = nil
				w.Header().Set("Content-Type", "video/mpeg")
			}
			if stage, err := flushMedia(rc, w, data); err != nil {
				reason = stage + "_failed"
				var timeout net.Error
				if errors.As(err, &timeout) && timeout.Timeout() {
					reason = stage + "_timeout"
				}
				return
			}
			now := time.Now()
			if sent == 0 {
				firstMS = now.Sub(started).Milliseconds()
				log.Info("tuner viewer started", "first_byte_ms", firstMS)
			} else {
				maxGap = max(maxGap, now.Sub(last))
			}
			sent += int64(len(data))
			last = now
			viewer.RecordFlush(last, firstMS, sent, maxGap)
		}
	}
}

// A warm tune may start with a 4 MiB replay. Allow a reader making
// progress one extra write window in total. Keep the usual five-second
// deadline for stalled readers and clear it between complete frames.
func flushMedia(rc *http.ResponseController, w http.ResponseWriter, data []byte) (string, error) {
	const window = 5 * time.Second
	deadline := time.Now().Add(window)
	limit := deadline.Add(window)
	var err error
	for {
		err = rc.SetWriteDeadline(deadline)
		if err != nil && !errors.Is(err, http.ErrNotSupported) {
			return "write_deadline", err
		}
		size := min(len(data), 256<<10)
		if n, writeErr := w.Write(data[:size]); writeErr != nil {
			return "write", writeErr
		} else if n != size {
			return "write", io.ErrShortWrite
		}
		data = data[size:]
		if len(data) == 0 {
			break
		}
		deadline = time.Now().Add(window)
		if deadline.After(limit) {
			deadline = limit
		}
	}
	if flushErr := rc.Flush(); flushErr != nil {
		return "flush", flushErr
	}
	if err == nil {
		if clearErr := rc.SetWriteDeadline(time.Time{}); clearErr != nil {
			return "clear_deadline", clearErr
		}
	}
	return "", nil
}

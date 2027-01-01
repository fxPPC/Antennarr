package engine

import (
	"time"

	"antennarr/internal/catalog"
)

const (
	codecRecheck  = 5 * time.Minute
	codecRecovery = 10 * time.Second
)

// A continuous decoder can keep the first video codec even after a new PMT
// and mux. Lock the codec for this tune, including gaps with no primary. Audio
// is normalised to AAC, so different source audio codecs remain compatible.
type videoContinuity struct {
	codec      string
	skips      int
	rejected   map[int64]time.Time
	retryUntil time.Time
}

// Inspect is authoritative. Catalogue values only order the race. In particular,
// a healthy source in another format must not be struck or evicted globally.
func (v *videoContinuity) accept(id int64, codec string, playing bool, now time.Time) bool {
	if v.codec == "" {
		v.codec = codec
	}
	if codec == v.codec {
		v.retryUntil = time.Time{}
		return true
	}
	v.skips++
	if v.rejected == nil {
		v.rejected = map[int64]time.Time{}
	}
	if len(v.rejected) >= maxRetryEntries {
		var oldest int64
		var at time.Time
		for key, t := range v.rejected {
			if at.IsZero() || t.Before(at) {
				oldest, at = key, t
			}
		}
		delete(v.rejected, oldest)
	}
	v.rejected[id] = now
	if !playing && v.retryUntil.IsZero() {
		v.retryUntil = now.Add(codecRecovery)
	}
	return false
}

func (v *videoContinuity) held(c catalog.Candidate, now time.Time) bool {
	at, ok := v.rejected[c.StreamID]
	if !ok {
		return false
	}
	if now.Sub(at) >= codecRecheck || (c.Codec == v.codec && c.LastSuccess > at.Unix()) {
		delete(v.rejected, c.StreamID)
		return false
	}
	return true
}

func (v *videoContinuity) different(c catalog.Candidate) bool {
	return v.codec != "" && c.Codec != "" && c.Codec != v.codec
}

// Codec names come from probes. Do not put arbitrary input into server logs.
func loggedCodec(codec string) string {
	switch codec {
	case "h264", "hevc", "mpeg2video", "mpeg1video", "av1", "vp9", "mpeg4":
		return codec
	}
	return "other"
}

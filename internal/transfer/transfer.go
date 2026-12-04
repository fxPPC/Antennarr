// Package transfer counts response-body bytes read from guarded provider clients.
package transfer

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

type Purpose uint32

const (
	Other Purpose = iota
	Guide
	Catalogue
	Probe
	LiveCandidate
	LivePrimary
	LiveStandby
	purposeCount
)

var labels = [purposeCount]string{"other", "guide", "catalogue_access", "media_probe", "live_candidate", "live_primary", "live_standby"}

// A feed's HTTP body may remain open across promotion or demotion. The gateway
// carries its source session context into requests for HLS playlists and segments.
type LiveRole struct{ current atomic.Uint32 }
type roleKey struct{}

func WithLiveRole(ctx context.Context) (context.Context, *LiveRole) {
	r := &LiveRole{}
	r.Set(LiveCandidate)
	return context.WithValue(ctx, roleKey{}, r), r
}

func (r *LiveRole) Set(purpose Purpose) {
	if r == nil {
		return
	}
	switch purpose {
	case LiveCandidate, LivePrimary, LiveStandby:
	default:
		purpose = Other
	}
	r.current.Store(uint32(purpose))
}

type Meter struct {
	started int64
	// Separate transport-decoded and other bytes so snapshots can sum the
	// same readings for the per-purpose totals and the decoded subset.
	bytes [purposeCount][2]atomic.Uint64
}

type Snapshot struct {
	Since                 int64             `json:"since"`
	BodyBytes             map[string]uint64 `json:"body_bytes"`
	TotalBodyBytes        uint64            `json:"total_body_bytes"`
	TransportDecodedBytes uint64            `json:"transport_decoded_bytes"`
}

func New() *Meter { return &Meter{started: time.Now().Unix()} }

func (m *Meter) Snapshot() Snapshot {
	v := Snapshot{Since: m.started, BodyBytes: make(map[string]uint64, purposeCount)}
	for p, label := range labels {
		decoded := m.bytes[p][1].Load()
		total := m.bytes[p][0].Load() + decoded
		v.BodyBytes[label] = total
		v.TotalBodyBytes += total
		v.TransportDecodedBytes += decoded
	}
	return v
}

type transport struct {
	meter   *Meter
	base    http.RoundTripper
	purpose Purpose
}

func (m *Meter) Transport(base http.RoundTripper, purpose Purpose) http.RoundTripper {
	return &transport{meter: m, base: base, purpose: purpose}
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil || resp.Body == http.NoBody {
		return resp, err
	}
	b := &body{ReadCloser: resp.Body, meter: t.meter, purpose: t.purpose}
	if t.purpose == LiveCandidate {
		b.live, _ = req.Context().Value(roleKey{}).(*LiveRole)
	}
	if resp.Uncompressed {
		b.decoded = 1
	}
	resp.Body = b
	return resp, nil
}

type body struct {
	io.ReadCloser
	meter   *Meter
	live    *LiveRole
	purpose Purpose
	decoded int
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		category := b.purpose
		if b.live != nil {
			category = Purpose(b.live.current.Load())
		}
		if category >= purposeCount {
			category = Other
		}
		b.meter.bytes[category][b.decoded].Add(uint64(n))
	}
	return n, err
}

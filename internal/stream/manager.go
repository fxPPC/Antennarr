// Package stream shares one bounded media pipeline per active channel.
package stream

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os/exec"
	"sort"
	"sync"
	"time"
)

// A 4 MiB standby replay arrives in a burst. At 1,316-byte output chunks,
// this queue allows that bounded burst plus headroom without evicting a viewer
// before its HTTP writer has a chance to run. Stalled readers remain bounded.
const subscriberSlots = 4096

var ErrBusy = errors.New("all tuners in use")

// ErrCodecChange asks the tuner to end this response before a different codec
// reaches the viewer. A new tune can then initialise a compatible decoder.
var ErrCodecChange = errors.New("video codec change requires a new tune")

type Runner func(context.Context, string, func([]byte)) error

type Manager struct {
	history           viewerHistory
	mu                sync.Mutex
	channels          map[string]*channel
	runners           map[string]*channel
	active, limit     int
	pending           *reconnect
	nextViewer        uint64
	grace             time.Duration
	runner            Runner
	transport         bool
	closing           bool
	admissionPaused   bool
	wg                sync.WaitGroup
	decodeThumbnail   thumbnailDecoder
	thumbnailBusy     bool
	thumbnailRevision uint64
}
type channel struct {
	id          string
	done        chan struct{}
	cancel      context.CancelFunc
	subscribers map[chan []byte]*viewer
	replay      []byte
	timer       *time.Timer
	thumbnail   thumbnailState
}

// Subscription identifies one downstream connection, never a person or a
// provider. Release is idempotent and returns the manager's terminal reason,
// if the manager closed the connection first.
type Subscription struct {
	history       *viewerHistory
	AdmissionWait time.Duration
	delivery      *delivery
	Data          <-chan []byte
	ID            uint64
	Join          string
	Release       func() string
}

type viewer struct {
	delivery              delivery
	peakBytes, peakChunks int
	id                    uint64
	cancelled             <-chan struct{}
	reason                string
	ready                 bool
	joining               bool // This viewer entered at the current replay point.
	sizes                 []int
	bytes                 int
}

// A viewer must be bounded by bytes as well as slots. Some HD pictures are
// larger than a hundred of the pipe reads that originally carried them.
func (v *viewer) offer(sub chan []byte, data []byte) bool {
	pending := len(sub)
	if pending == 0 {
		v.bytes = 0
		v.sizes = v.sizes[:0]
	} else {
		for len(v.sizes) > pending {
			v.bytes -= v.sizes[0]
			v.sizes = v.sizes[1:]
		}
	}
	if pending == cap(sub) || (pending > 0 && v.bytes+len(data) > 8<<20) {
		return false
	}
	sub <- data // There is only one sender, and a reader can only free space.
	v.sizes = append(v.sizes, len(data))
	v.bytes += len(data)
	v.peakBytes = max(v.peakBytes, v.bytes)
	v.peakChunks = max(v.peakChunks, len(v.sizes))
	return true
}

type Outgoing struct {
	Connections       []Connection `json:"connections"`
	ReconnectPending  bool         `json:"reconnect_pending,omitempty"`
	Channel           string       `json:"channel_id"`
	Viewers           int          `json:"viewers"`
	ThumbnailRevision uint64       `json:"thumbnail_revision,omitempty"`
}
type Status struct {
	Viewers  int        `json:"viewers"`
	Channels int        `json:"active_channels"`
	Limit    int        `json:"max_outgoing_streams"`
	Outgoing []Outgoing `json:"outgoing_streams"`
}

func New(limit int, grace time.Duration, runner Runner) *Manager {
	return &Manager{channels: map[string]*channel{}, runners: map[string]*channel{}, limit: limit, grace: grace, runner: runner}
}

// NewTransport shares frame-aligned MPEG-TS output and starts each viewer at a
// random-access picture. New remains available for opaque chunk producers.
func NewTransport(limit int, grace time.Duration, runner Runner) *Manager {
	m := New(limit, grace, runner)
	m.transport = true
	return m
}

// SetLimit applies to new viewers; existing playback is never evicted.
func (m *Manager) SetLimit(limit int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.limit = limit
	m.signalReconnectLocked()
}
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := Status{Limit: m.limit, Viewers: m.active, Channels: len(m.channels), Outgoing: []Outgoing{}}
	for id, c := range m.channels {
		if len(c.subscribers) > 0 {
			row := Outgoing{Channel: id, Viewers: len(c.subscribers), ThumbnailRevision: c.thumbnail.revision,
				ReconnectPending: m.pending != nil && m.pending.source == c}
			for sub, v := range c.subscribers {
				row.Connections = append(row.Connections, v.connection(len(sub)))
			}
			sort.Slice(row.Connections, func(i, j int) bool { return row.Connections[i].ViewerID < row.Connections[j].ViewerID })
			out.Outgoing = append(out.Outgoing, row)
		}
	}
	sort.Slice(out.Outgoing, func(i, j int) bool { return out.Outgoing[i].Channel < out.Outgoing[j].Channel })
	return out
}
func (m *Manager) Subscribe(id, fixture string) (<-chan []byte, func(), error) {
	sub, err := m.SubscribeViewer(context.Background(), id, fixture)
	if err != nil {
		return nil, nil, err
	}
	return sub.Data, func() { sub.Release() }, nil
}

// SubscribeViewer binds cancellation to one slot, independently of a blocked
// HTTP writer. The shared controller owns a separate context.
func (m *Manager) SubscribeViewer(request context.Context, id, fixture string) (*Subscription, error) {
	return m.SubscribeGuarded(request, id, fixture, nil)
}

func (m *Manager) subscribeLocked(request context.Context, id, fixture string, pending *reconnect) (*Subscription, error) {
	if err := request.Err(); err != nil {
		return nil, err
	}
	if m.admissionPaused {
		return nil, ErrBusy
	}
	if m.closing {
		return nil, errors.New("shutting down")
	}
	if m.active >= m.limit || m.channels[id] == nil {
		// A replacement request can arrive before the previous request's
		// cancellation callback runs. Even with a free viewer slot, a new
		// channel may need a provider connection held by the abandoned one.
		for _, ch := range m.channels {
			for sub, v := range ch.subscribers {
				select {
				case <-v.cancelled:
					m.detachLocked(ch, sub, "request_cancelled", true)
					m.idleLocked(ch.id, ch)
				default:
				}
			}
		}
		if m.active >= m.limit {
			return nil, ErrBusy
		}
	}
	join := "shared"
	c := m.channels[id]
	if c == nil {
		join = "fresh"
		// A channel change must not compete with unused grace-period feeds.
		for oldID, old := range m.channels {
			if len(old.subscribers) == 0 {
				if old.timer != nil {
					old.timer.Stop()
				}
				delete(m.channels, oldID)
				m.resetThumbnail(old)
				old.cancel()
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		previous := m.runners[id]
		if previous != nil {
			join = "retune"
		}
		c = &channel{id: id, done: make(chan struct{}), cancel: cancel, subscribers: map[chan []byte]*viewer{}}
		m.channels[id] = c
		m.runners[id] = c
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer close(c.done)
			// Returning quickly to a channel must not overlap its previous
			// controller's feed cleanup, metrics, or live-status teardown.
			if previous != nil {
				<-previous.done
			}
			reason := "cancelled"
			if ctx.Err() == nil {
				started := time.Now()
				emit := func(b []byte) { m.broadcast(c, b, nil, nil) }
				if m.transport {
					var frames transportFrames
					emit = func(b []byte) {
						frames.push(b, func(frame, tables, cold []byte) { m.broadcast(c, frame, tables, cold) }, func() { m.resetViewers(c) })
					}
				}
				runCtx := context.WithValue(ctx, thumbnailContextKey{}, func(codec string, newMux bool) func([]byte) bool {
					return m.thumbnailHandoff(c, codec, newMux)
				})
				err := m.runner(runCtx, fixture, emit)
				if ctx.Err() == nil {
					reason = pipelineReason(err)
					slog.Warn("channel pipeline ended", "channel_id", LogChannelID(id), "reason", reason, "duration_ms", time.Since(started).Milliseconds())
				} else {
					slog.Debug("channel pipeline stopped", "channel_id", LogChannelID(id), "reason", "cancelled", "duration_ms", time.Since(started).Milliseconds())
				}
			}
			m.finish(id, c, reason)
		}()
	}
	if c.timer != nil {
		join = "reconnect"
		c.timer.Stop()
		c.timer = nil
	}
	sub := make(chan []byte, subscriberSlots)
	m.nextViewer++
	v := &viewer{id: m.nextViewer, cancelled: request.Done(), ready: !m.transport}
	var waited time.Duration
	if pending != nil {
		waited = time.Since(pending.since)
	}
	v.delivery.started = time.Now()
	v.delivery.join = join
	v.delivery.waited = waited
	c.subscribers[sub] = v
	m.active++
	release := func(reason string) string {
		m.mu.Lock()
		defer m.mu.Unlock()
		if c.subscribers[sub] != nil {
			m.detachLocked(c, sub, reason, true)
			m.idleLocked(id, c)
		}
		return v.reason
	}
	stop := context.AfterFunc(request, func() { release("request_cancelled") })
	return &Subscription{Data: sub, ID: v.id, Join: join, AdmissionWait: waited,
		history: &m.history, delivery: &v.delivery, Release: func() string {
			stop()
			return release("")
		}}, nil
}
func (m *Manager) resetViewers(c *channel) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.replay = nil
	for _, v := range c.subscribers {
		v.ready = false
	}
}

func (m *Manager) broadcast(c *channel, b, tables, cold []byte) {
	// Runner memory may be reused; subscribers share this immutable copy.
	data := append([]byte(nil), b...)
	if cold == nil {
		cold = data
	}
	m.mu.Lock()
	var evicted []*viewer
	if len(tables) > 0 {
		c.replay = append(c.replay[:0], tables...)
	}
	if len(c.replay) > 0 {
		if len(c.replay)+len(cold) > maxReplay {
			c.replay = nil
		} else {
			c.replay = append(c.replay, cold...)
		}
	}
	var first []byte
	for sub, v := range c.subscribers {
		send := data
		if !v.ready {
			if first == nil {
				switch {
				case len(tables) > 0:
					first = append(tables[:len(tables):len(tables)], data...)
				case len(c.replay) > 0 && len(cold) > 0:
					// A cached picture alone would commit HTTP 200 during
					// an outage. Wait for a complete live frame, included
					// in this replay, before starting a shared viewer.
					first = append([]byte(nil), c.replay...)
				default:
					continue
				}
			}
			send = first
			v.ready, v.joining = true, true
		} else if len(tables) > 0 {
			v.joining = false
		} else if v.joining {
			send = cold
		}
		if len(send) == 0 {
			continue
		}
		if !v.offer(sub, send) {
			evicted = append(evicted, v)
			m.detachLocked(c, sub, "viewer_buffer_full", true)
		}
	}
	m.offerThumbnail(c, data, tables)
	m.idleLocked(c.id, c)
	m.mu.Unlock()
	// Neither logging nor a stalled reader should hold the manager lock.
	for _, v := range evicted {
		slog.Warn("viewer disconnected", "channel_id", LogChannelID(c.id), "viewer_id", v.id, "reason", "viewer_buffer_full", "buffer_slots", subscriberSlots, "queued_bytes", v.bytes, "queued_chunks", len(v.sizes))
	}
}

// Call with the lock held for a currently attached subscriber. A finished
// producer may have valid media in flight. An evicted or stopped viewer must
// not keep draining megabytes after the slot has been released.
func (m *Manager) detachLocked(c *channel, sub chan []byte, reason string, discard bool) {
	v := c.subscribers[sub]
	v.reason = reason
	v.delivery.finishQueue(v.peakBytes, v.peakChunks)
	delete(c.subscribers, sub)
	m.active--
	m.signalReconnectLocked()
	close(sub)
	if discard {
		for range sub {
		}
	}
}

func (m *Manager) idleLocked(id string, c *channel) {
	if m.channels[id] != c || len(c.subscribers) != 0 || c.timer != nil {
		return
	}
	if c.thumbnail.cancel != nil {
		c.thumbnail.cancel()
	}
	// Stop cannot retract an expired callback waiting to acquire m.mu.
	// After a quick reconnect and disconnect only the latest grace timer owns
	// this channel.
	var timer *time.Timer
	timer = time.AfterFunc(m.grace, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.channels[id] == c && c.timer == timer && len(c.subscribers) == 0 {
			// A zero grace period can otherwise remove a pipeline between
			// notifying the waiter and its next admission attempt. Preserve
			// only that channel, at most to the original overlap deadline.
			if p := m.pending; p != nil && p.source == c && !m.closing {
				if left := time.Until(p.since.Add(reconnectWindow)); left > 0 {
					p.heldTimer = timer
					timer.Reset(left)
					return
				}
			}
			delete(m.channels, id)
			c.cancel()
		}
	})
	c.timer = timer
}
func (m *Manager) finish(id string, c *channel, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.channels[id] == c {
		delete(m.channels, id)
	}
	m.resetThumbnail(c)
	if m.runners[id] == c {
		delete(m.runners, id)
	}
	if c.timer != nil {
		c.timer.Stop()
	}
	for sub := range c.subscribers {
		m.detachLocked(c, sub, reason, false)
	}
}

// Stop ends every viewer of one shared channel and cancels its upstream pair.
// Removing the channel first lets a later tune start a fresh controller safely.
func (m *Manager) Stop(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.channels[id]
	if c == nil {
		return false
	}
	delete(m.channels, id)
	m.resetThumbnail(c)
	if c.timer != nil {
		c.timer.Stop()
	}
	c.cancel()
	for sub := range c.subscribers {
		m.detachLocked(c, sub, "channel_stopped", true)
	}
	return true
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closing = true
	m.signalReconnectLocked()
	for _, c := range m.channels {
		if c.timer != nil {
			c.timer.Stop()
		}
		m.resetThumbnail(c)
		c.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}
func FixtureRunner(binary, dir string) Runner {
	return func(ctx context.Context, fixture string, emit func([]byte)) error {
		if fixture != "720" && fixture != "480" && fixture != "mpeg2" && fixture != "hevc576" {
			return errors.New("invalid fixture")
		}
		cmd := exec.CommandContext(ctx, binary, "-nostdin", "-hide_banner", "-loglevel", "error", "-re", "-stream_loop", "-1", "-i", dir+"/"+fixture+".ts", "-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-mpegts_flags", "+resend_headers", "-f", "mpegts", "pipe:1")
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err = cmd.Start(); err != nil {
			return err
		}
		buf := make([]byte, 188*7)
		for {
			n, e := io.ReadFull(stdout, buf)
			if n > 0 {
				emit(buf[:n])
			}
			if e != nil {
				break
			}
		}
		return cmd.Wait()
	}
}

// WithIdle prevents a new tune racing a channel-lineup replacement. Existing
// playback is never interrupted; callers receive ErrBusy until viewers leave.
func (m *Manager) WithIdle(fn func() error) error {
	m.mu.Lock()
	if m.active > 0 || m.closing || m.admissionPaused || m.pending != nil {
		m.mu.Unlock()
		return ErrBusy
	}
	m.admissionPaused = true
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.admissionPaused = false; m.mu.Unlock() }()
	return fn()
}

// LogChannelID preserves ordinary channel keys for correlation. Imported
// lineups can contain free-form IDs, including URLs with viewer credentials.
func LogChannelID(id string) string {
	if len(id) == 0 || len(id) > 100 {
		return "redacted"
	}
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			continue
		}
		return "redacted"
	}
	return id
}

// Only fixed internal messages are public diagnostics; arbitrary runner errors
// can contain upstream credentials and are deliberately reduced to a category.
func pipelineReason(err error) string {
	if err == nil {
		return "unexpected_end"
	}
	if errors.Is(err, ErrCodecChange) {
		return "video_codec_change"
	}
	switch err.Error() {
	case "no eligible sources configured":
		return "no_eligible_sources"
	case "output backpressure":
		return "output_backpressure"
	default:
		return "pipeline_error"
	}
}

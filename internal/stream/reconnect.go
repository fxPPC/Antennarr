package stream

import (
	"context"
	"errors"
	"time"
)

// An overlapping HTTP request can arrive just before the player releases the
// old one. Only one request across the fleet may wait, and only for a channel
// that was already playing. A wait is neither a viewer nor an upstream slot.
const reconnectWindow = 250 * time.Millisecond

var ErrTunePaused = errors.New("tune admission paused")

type reconnect struct {
	source    *channel
	since     time.Time
	wake      chan struct{}
	heldTimer *time.Timer // grace expired while the released slot was being reclaimed
}

// Called under m.mu. Never block a running channel on the waiting handler.
func (m *Manager) signalReconnectLocked() {
	p := m.pending
	if p == nil || (!m.closing && m.active >= m.limit && m.channels[p.source.id] == p.source) {
		return
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// SubscribeGuarded holds the application's admission gate only during a tune
// attempt, never during the overlap wait. The second gate must be non-blocking.
// Wait for capacity, never infer that two requests belong to the same player.
func (m *Manager) SubscribeGuarded(ctx context.Context, id, fixture string, begin func(retry bool) (func(), bool)) (*Subscription, error) {
	var pending *reconnect
	attempt := func() (*Subscription, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if begin != nil {
			unlock, ok := begin(pending != nil)
			if !ok {
				return nil, ErrTunePaused
			}
			defer unlock()
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		c := m.channels[id]
		if pending != nil && (m.closing || c != pending.source || time.Since(pending.since) >= reconnectWindow) {
			// Never undo Stop, revive a failed pipeline, or join a different
			// instance with a reused ID.
			return nil, ErrBusy
		}
		sub, err := m.subscribeLocked(ctx, id, fixture, pending)
		if err == ErrBusy && pending == nil && !m.admissionPaused && m.pending == nil &&
			c != nil && len(c.subscribers) > 0 && m.active == m.limit {
			pending = &reconnect{source: c, since: time.Now(), wake: make(chan struct{}, 1)}
			m.pending = pending
		}
		return sub, err
	}

	sub, err := attempt()
	if pending == nil {
		return sub, err
	}
	defer func() {
		m.mu.Lock()
		m.pending = nil
		// If admission failed after grace expired, release the idle feed now.
		// A successful join clears c.timer. Never reset a newer grace timer.
		c := pending.source
		if pending.heldTimer != nil && !m.closing && m.channels[id] == c && c.timer == pending.heldTimer {
			c.timer.Reset(0)
		}
		m.mu.Unlock()
	}()
	timer := time.NewTimer(time.Until(pending.since.Add(reconnectWindow)))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ErrBusy
	case <-pending.wake:
		return attempt()
	}
}

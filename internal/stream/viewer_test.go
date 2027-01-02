package stream

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

func TestImmediateRetuneReclaimsOnlyCancelledRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(2, time.Minute, func(ctx context.Context, _ string, _ func([]byte)) error {
			<-ctx.Done()
			return ctx.Err()
		})
		defer m.Close()
		subscribe := func(ctx context.Context, id string) *Subscription {
			t.Helper()
			v, err := m.SubscribeViewer(ctx, id, id)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		ctx, cancel := context.WithCancel(t.Context())
		old := subscribe(ctx, "abc")
		steady := subscribe(t.Context(), "abc")
		if old.Join != "fresh" || steady.Join != "shared" || old.ID == steady.ID {
			t.Fatal("missing viewer identity or connection type")
		}
		if _, err := m.SubscribeViewer(t.Context(), "different", ""); !errors.Is(err, ErrBusy) {
			t.Fatal("active viewer was pre-empted")
		}
		cancel()
		// Do not yield or release the old handler. Its HTTP writer could be
		// blocked while a client is reconnecting.
		next := subscribe(t.Context(), "different")
		if _, err := m.SubscribeViewer(ctx, "abc", ""); !errors.Is(err, context.Canceled) {
			t.Fatal("already abandoned request admitted")
		}
		synctest.Wait()
		if old.Release() != "request_cancelled" || old.Release() != "request_cancelled" || m.Status().Viewers != 2 {
			t.Fatal("duplicate release affected the replacement", m.Status())
		}
		select {
		case <-steady.Data:
			t.Fatal("unrelated viewer disconnected")
		default:
		}
		if !m.Stop("abc") || steady.Release() != "channel_stopped" || m.Status().Viewers != 1 {
			t.Fatal("explicit stop lost its cause or stopped another session")
		}
		next.Release()
		if m.Status().Viewers != 0 {
			t.Fatal("slot leaked")
		}
	})
}

func TestImmediateRetuneWithSpareSlotFreesOldUpstream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopped := make(chan struct{})
		m := New(2, time.Minute, func(ctx context.Context, id string, _ func([]byte)) error {
			<-ctx.Done()
			if id == "old" {
				close(stopped)
			}
			return ctx.Err()
		})
		defer m.Close()
		old, err := m.SubscribeViewer(t.Context(), "old", "old")
		if err != nil {
			t.Fatal(err)
		}
		defer old.Release()
		synctest.Wait()
		// Model a cancelled request whose AfterFunc has not yet run. The
		// downstream limit has room, but a provider may allow only one feed.
		done := make(chan struct{})
		close(done)
		m.mu.Lock()
		for _, v := range m.channels["old"].subscribers {
			v.cancelled = done
		}
		m.mu.Unlock()
		next, err := m.SubscribeViewer(t.Context(), "new", "new")
		if err != nil {
			t.Fatal(err)
		}
		defer next.Release()
		synctest.Wait()
		select {
		case <-stopped:
		default:
			t.Fatal("abandoned channel retained its upstream through the grace period")
		}
		if old.Release() != "request_cancelled" || m.Status().Viewers != 1 || m.Status().Channels != 1 {
			t.Fatal("replacement lost a slot or retained the cancelled viewer", m.Status())
		}
	})
}

func TestStaleGraceCallbackCannotEndNewGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(1, time.Second, func(ctx context.Context, _ string, _ func([]byte)) error {
			<-ctx.Done()
			return ctx.Err()
		})
		defer m.Close()
		sub, err := m.SubscribeViewer(t.Context(), "a", "a")
		if err != nil {
			t.Fatal(err)
		}
		sub.Release()
		// Simulate Stop losing the race with an expired callback. The old
		// callback can run after a second disconnect installed its own timer.
		m.mu.Lock()
		c := m.channels["a"]
		c.timer = nil
		m.grace = 3 * time.Second
		m.idleLocked("a", c)
		m.mu.Unlock()
		time.Sleep(2 * time.Second)
		if m.Status().Channels != 1 {
			t.Fatal("stale timer ended a warm pipeline")
		}
		again, err := m.SubscribeViewer(t.Context(), "a", "a")
		if err != nil || again.Join != "reconnect" {
			t.Fatal("lost the warm channel", err)
		}
		again.Release()
		time.Sleep(4 * time.Second)
		if m.Status().Channels != 0 {
			t.Fatal("new idle timer did not release pipeline")
		}
	})
}

func TestOverflowAndPipelineFailureKeepDistinctReasons(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pump := make(chan struct{})
		m := New(2, time.Second, func(ctx context.Context, _ string, emit func([]byte)) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case _, ok := <-pump:
					if !ok {
						return fmt.Errorf("private diagnostic: %w", ErrCodecChange)
					}
					emit([]byte{1})
				}
			}
		})
		defer m.Close()
		slow, err := m.SubscribeViewer(t.Context(), "same", "")
		if err != nil {
			t.Fatal(err)
		}
		fast, err := m.SubscribeViewer(t.Context(), "same", "")
		if err != nil {
			t.Fatal(err)
		}
		for range subscriberSlots + 2 {
			pump <- struct{}{}
			if len(<-fast.Data) != 1 {
				t.Fatal("healthy viewer interrupted")
			}
		}
		if len(slow.Data) != 0 || slow.Release() != "viewer_buffer_full" || m.Status().Viewers != 1 {
			t.Fatal("slow viewer was not independently evicted")
		}
		close(pump)
		if _, ok := <-fast.Data; ok || fast.Release() != "video_codec_change" || m.Status().Viewers != 0 {
			t.Fatal("missing clean retune reason")
		}
	})
}

// Simultaneous joins can share a snapshot, but the producer will reuse
// the live cache as soon as another random-access picture arrives.
func TestViewerReplaySharedAcrossJoinsAndBounded(t *testing.T) {
	m := NewTransport(4, time.Minute, func(ctx context.Context, _ string, _ func([]byte)) error {
		<-ctx.Done()
		return ctx.Err()
	})
	defer m.Close()
	join := func() <-chan []byte {
		t.Helper()
		viewer, err := m.SubscribeViewer(t.Context(), "live", "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { viewer.Release() })
		return viewer.Data
	}
	steady := join()
	m.mu.Lock()
	c := m.channels["live"]
	m.mu.Unlock()
	m.broadcast(c, []byte("A"), []byte("tables"), nil)
	left, right := join(), join()
	if len(left) != 0 || len(right) != 0 {
		t.Fatal("cached video started a viewer before the next frame")
	}
	m.broadcast(c, []byte("B"), nil, nil)
	m.broadcast(c, []byte("C"), []byte("tables"), nil)
	if len(left) != 2 || len(right) != 2 || len(steady) != 3 {
		t.Fatal("unexpected frame count")
	}
	a, b := <-left, <-right
	if string(a) != "tablesAB" || string(b) != "tablesAB" || &a[0] != &b[0] {
		t.Fatal("the replay snapshot changed or was copied per viewer")
	}
	if string(<-steady) != "tablesA" || string(<-steady) != "B" || string(<-steady) != "C" {
		t.Fatal("replay altered the existing viewer")
	}
	m.broadcast(c, make([]byte, maxReplay), nil, nil)
	late := join()
	m.broadcast(c, []byte("D"), nil, nil)
	if len(late) != 0 {
		t.Fatal("new viewer started from an oversized replay")
	}
	m.broadcast(c, []byte("E"), []byte("tables"), nil)
	if len(late) != 1 || string(<-late) != "tablesE" {
		t.Fatal("new viewer missed the next usable entry point")
	}
}

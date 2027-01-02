package stream

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func waitManager(n int) *Manager {
	return New(n, time.Second, func(ctx context.Context, _ string, _ func([]byte)) error {
		<-ctx.Done()
		return ctx.Err()
	})
}

func attach(t *testing.T, m *Manager, id string) *Subscription {
	t.Helper()
	v, err := m.SubscribeViewer(t.Context(), id, id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// While full, only a viewer of an active channel gets a single bounded
// opportunity to overlap. No slot or provider capacity is borrowed.
func TestReconnectOneWaiterAcrossFleetAndTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := waitManager(2)
		defer m.Close()
		a, b := attach(t, m, "a"), attach(t, m, "b")
		defer a.Release()
		defer b.Release()
		started := time.Now()
		result := make(chan error, 1)
		go func() {
			_, err := m.SubscribeViewer(t.Context(), "a", "a")
			result <- err
		}()
		synctest.Wait()
		if s := m.Status(); s.Viewers != 2 || !s.Outgoing[0].ReconnectPending || s.Outgoing[1].ReconnectPending {
			t.Fatalf("unexpected overlap status: %+v", s)
		}
		for _, id := range []string{"a", "b", "c"} {
			if _, err := m.SubscribeViewer(t.Context(), id, id); err != ErrBusy || time.Since(started) != 0 {
				t.Fatalf("second waiter %q: %v after %v", id, err, time.Since(started))
			}
		}
		time.Sleep(249 * time.Millisecond)
		if len(result) != 0 || m.Status().Viewers != 2 {
			t.Fatal("early refusal or overbooking")
		}
		if err := <-result; err != ErrBusy || time.Since(started) != 250*time.Millisecond {
			t.Fatalf("overlap ended after %v with %v", time.Since(started), err)
		}
		if m.Status().Outgoing[0].ReconnectPending || m.Status().Viewers != 2 {
			t.Fatal("timed out wait leaked or evicted another viewer")
		}
		started = time.Now()
		if _, err := m.SubscribeViewer(t.Context(), "c", "c"); err != ErrBusy || time.Since(started) != 0 {
			t.Fatal("unrelated channel waited")
		}
	})
}

func TestReconnectWakeChecksCurrentAdmission(t *testing.T) {
	for _, action := range []string{"cancel", "cancel-at-retry", "stop", "close", "expand", "shrink", "maintenance", "replace", "deadline"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := waitManager(1)
				defer m.Close()
				first := attach(t, m, "a")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var gate atomic.Bool
				var calls atomic.Int32
				guard := func(retry bool) (func(), bool) {
					calls.Add(1)
					if retry {
						switch action {
						case "maintenance":
							return nil, false
						case "cancel-at-retry":
							cancel()
						case "replace":
							m.Stop("a")
							if _, err := m.SubscribeViewer(t.Context(), "a", "a"); err != nil {
								t.Error(err)
							}
						case "deadline":
							time.Sleep(230 * time.Millisecond)
						}
					}
					if gate.Swap(true) {
						t.Error("admission gate already held")
					}
					return func() { gate.Store(false) }, true
				}
				var got *Subscription
				var err error
				started := time.Now()
				go func() { got, err = m.SubscribeGuarded(ctx, "a", "a", guard) }()
				synctest.Wait()
				if gate.Load() || calls.Load() != 1 || !m.Status().Outgoing[0].ReconnectPending {
					t.Fatal("did not release gate before waiting")
				}
				time.Sleep(20 * time.Millisecond)
				want, occupied := ErrBusy, 0
				switch action {
				case "cancel":
					cancel()
					want, occupied = context.Canceled, 1
				case "cancel-at-retry":
					first.Release()
					want = context.Canceled
				case "stop":
					m.Stop("a")
				case "close":
					m.Close()
				case "expand":
					m.SetLimit(2)
					want, occupied = nil, 2
				case "shrink":
					m.SetLimit(0)
					first.Release()
				case "maintenance":
					first.Release()
					want = ErrTunePaused
				case "replace":
					first.Release()
					occupied = 1
				case "deadline":
					first.Release()
				}
				if action == "shrink" {
					time.Sleep(230 * time.Millisecond)
				}
				if action == "deadline" {
					synctest.Wait()
					time.Sleep(230 * time.Millisecond)
				}
				synctest.Wait()
				if !errors.Is(err, want) || (got == nil) != (want != nil) ||
					gate.Load() || m.pending != nil || m.Status().Viewers != occupied {
					t.Fatalf("unexpected admission %v, %v, status %+v", got, err, m.Status())
				}
				if got != nil {
					if got.Join != "shared" || got.AdmissionWait != 20*time.Millisecond || calls.Load() != 2 {
						t.Fatal("new capacity failed to wake waiter")
					}
					got.Release()
				}
				if action != "deadline" && action != "shrink" && time.Since(started) != 20*time.Millisecond {
					t.Fatal("did not wake immediately")
				}
			})
		})
	}
}

func TestReconnectBurstAdmitsOnlyReleasedSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := waitManager(1)
		defer m.Close()
		first := attach(t, m, "a")
		const attempts = 64
		start := make(chan struct{})
		results := make(chan *Subscription, attempts)
		for range attempts {
			go func() {
				<-start
				v, err := m.SubscribeViewer(t.Context(), "a", "a")
				if err != nil && err != ErrBusy {
					t.Error(err)
				}
				results <- v
			}()
		}
		close(start)
		synctest.Wait()
		if s := m.Status(); s.Viewers != 1 || !s.Outgoing[0].ReconnectPending || len(results) != attempts-1 {
			t.Fatalf("burst occupied extra capacity or waiters: %+v", s)
		}
		for range attempts - 1 {
			if v := <-results; v != nil {
				t.Fatal("overbooked", v.ID)
			}
		}
		first.Release()
		v := <-results
		if v == nil || v.ID != first.ID+1 || v.Join != "reconnect" || m.Status().Viewers != 1 {
			t.Fatal("did not reuse one released slot", m.Status())
		}
		v.Release()
	})
}

func TestDeliveryCountersDuringConcurrentDrain(t *testing.T) {
	const frames = 1024
	start := make(chan struct{})
	m := New(1, time.Second, func(ctx context.Context, _ string, emit func([]byte)) error {
		<-start
		for n := range frames {
			emit(make([]byte, n%64+1))
		}
		<-ctx.Done()
		return ctx.Err()
	})
	defer m.Close()
	v := attach(t, m, "a")
	defer v.Release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		var sent int64
		for range frames {
			sent += int64(len(<-v.Data))
			v.RecordFlush(time.Now(), 0, sent, 0)
		}
	}()
	close(start)
	var last int64
	for range frames {
		c := m.Status().Outgoing[0].Connections[0]
		if c.BytesFlushed < last || c.QueuedBytes < c.QueuedChunks || c.QueuedBytes > 64*c.QueuedChunks ||
			c.QueuedBytes > c.PeakQueuedBytes || c.QueuedChunks > c.PeakQueuedChunks {
			t.Fatal("inconsistent live queue", c)
		}
		last = c.BytesFlushed
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery stalled")
	}
	if c := m.Status().Outgoing[0].Connections[0]; c.QueuedBytes != 0 || c.QueuedChunks != 0 || c.BytesFlushed != frames*65/2 {
		t.Fatal("drained queue shows stale data", c)
	}
}

func TestReconnectZeroGraceKeepsOnlyPendingChannel(t *testing.T) {
	for _, action := range []string{"join", "cancel", "stop", "close", "timeout"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var starts atomic.Int32
				m := New(1, 0, func(ctx context.Context, _ string, _ func([]byte)) error {
					starts.Add(1)
					<-ctx.Done()
					return ctx.Err()
				})
				defer m.Close()
				old := attach(t, m, "a")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				resume := make(chan struct{})
				var got *Subscription
				var err error
				go func() {
					got, err = m.SubscribeGuarded(ctx, "a", "a", func(retry bool) (func(), bool) {
						if retry {
							// Model the handler being descheduled just before reacquiring admission.
							select {
							case <-resume:
							case <-ctx.Done():
							}
						}
						return func() {}, true
					})
				}()
				synctest.Wait()
				time.Sleep(50 * time.Millisecond)
				old.Release()
				synctest.Wait()
				time.Sleep(5 * time.Millisecond)
				if s := m.Status(); s.Channels != 1 || s.Viewers != 0 {
					t.Fatal("zero-grace timer removed pending pipeline", s)
				}
				switch action {
				case "cancel":
					cancel()
				case "stop":
					m.Stop("a")
				case "close":
					m.Close()
				case "timeout":
					time.Sleep(195 * time.Millisecond)
					synctest.Wait()
					if m.Status().Channels != 0 {
						t.Fatal("controller retained beyond overlap deadline")
					}
				}
				close(resume)
				synctest.Wait()
				if action == "join" {
					if err != nil || got == nil || got.Join != "reconnect" || got.AdmissionWait != 55*time.Millisecond {
						t.Fatal("did not reuse the warm channel", got, err)
					}
					got.Release()
					synctest.Wait()
				} else if got != nil || err == nil {
					t.Fatal("reconnected after cancellation, stop or timeout", got, err)
				}
				if s := m.Status(); s.Channels != 0 || s.Viewers != 0 || starts.Load() != 1 {
					t.Fatal("pipeline leaked or restarted", s, starts.Load())
				}
			})
		})
	}
}

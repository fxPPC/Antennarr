package admin

import (
	"testing"
	"time"
)

func TestReconnectAdmissionNeverBlocksOnMaintenance(t *testing.T) {
	a := &API{}
	a.operations.Lock()
	done := make(chan bool, 1)
	go func() {
		release, ok := a.TryBeginTune()
		if ok {
			release()
		}
		done <- ok
	}()
	select {
	case ok := <-done:
		a.operations.Unlock()
		if ok {
			t.Fatal("overlapped an exclusive operation")
		}
	case <-time.After(time.Second):
		a.operations.Unlock()
		t.Fatal("retry blocked behind administration")
	}
	a.maintenance.Store(true)
	if _, ok := a.TryBeginTune(); ok {
		t.Fatal("admitted during restart")
	}
	a.maintenance.Store(false)
	release, ok := a.TryBeginTune()
	if !ok || a.operations.TryLock() {
		t.Fatal("missing admission guard")
	}
	release()
	if !a.operations.TryLock() {
		t.Fatal("gate leaked")
	}
	a.operations.Unlock()
}

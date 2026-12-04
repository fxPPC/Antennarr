package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"antennarr/internal/media"
)

func TestBusyPresentationDecoderPreservesPendingHints(t *testing.T) {
	engine := &Engine{Binary: "unused"}
	f := &feed{ready: true, info: media.Info{Codec: "h264"}, ctx: context.Background()}
	for _, stamp := range []uint64{90000, 74000, 93000, 77000, 96000, 80000} {
		if err := f.analyzer.Push(clockPackets(stamp, 1)); err != nil {
			t.Fatal(err)
		}
	}
	hints := f.analyzer.Snapshot().VideoReorders
	if hints < 3 {
		t.Fatalf("fixture produced only %d reorder hints", hints)
	}
	release := media.TryLiveVideoCheck(true, false)
	if release == nil {
		t.Fatal("test could not reserve the live decoder")
	}
	// An empty sample releases our reserved slot without starting a subprocess.
	var once sync.Once
	free := func() { once.Do(func() { release(context.Background(), "", nil) }) }
	defer free()

	now := time.Now()
	var workers sync.WaitGroup
	engine.checkVideo(f, now, &workers, nil, false)
	if f.checkedReorders != 0 || !f.nextPresentationCheck.After(now) ||
		f.nextPresentationCheck.Sub(now) >= time.Second {
		t.Fatalf("busy decoder consumed evidence or set an inappropriate retry: %d, %s", f.checkedReorders, f.nextPresentationCheck.Sub(now))
	}
	free()
	engine.checkVideo(f, f.nextPresentationCheck, &workers, nil, false)
	workers.Wait()
	if f.checkedReorders != hints {
		t.Fatalf("queued hints were lost without new input: recorded %d of %d", f.checkedReorders, hints)
	}
}

func TestBlockedPresentationVerdictDoesNotHoldOtherTuners(t *testing.T) {
	fixtures := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if fixtures == "" {
		t.Skip("requires generated media fixtures")
	}
	sample, err := os.ReadFile(filepath.Join(fixtures, "bframes.ts"))
	if err != nil {
		t.Fatal(err)
	}
	frame := 0
	damagePresentationTimes(sample, &frame)
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	if check := media.TryLiveVideoCheck(true, false); check == nil || check(context.Background(), binary, sample) != media.VideoRewind {
		t.Fatal("fixture did not contain a confirmed presentation fault")
	}
	engine := &Engine{Binary: binary}
	newSource := func(ctx context.Context) *feed {
		t.Helper()
		f := &feed{ready: true, info: media.Info{Codec: "h264"}, ctx: ctx, ring: []chunk{{data: sample}}, ringBytes: len(sample)}
		if err := f.analyzer.Push(sample); err != nil {
			t.Fatal(err)
		}
		return f
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	retired, other := newSource(ctx), newSource(context.Background())
	// Keep the first tuner's event queue full, just as a slow consumer can.
	full := make(chan event, 1)
	full <- event{}
	var workers sync.WaitGroup
	defer func() {
		stop()
		select {
		case <-full:
		default:
		}
		workers.Wait()
	}()
	engine.checkVideo(retired, time.Now(), &workers, full, false)
	if retired.checkedReorders == 0 {
		t.Fatal("first source was not admitted")
	}

	available := make(chan event, 1)
	deadline := time.Now().Add(5 * time.Second)
	for other.checkedReorders == 0 && time.Now().Before(deadline) {
		engine.checkVideo(other, time.Now(), &workers, available, false)
		if other.checkedReorders == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	select {
	case result := <-available:
		if result.f != other || !result.presentationFault {
			t.Fatal("wrong tuner received a verdict")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a stalled tuner blocked the other tuner's decoder")
	}
	stop()
	exited := make(chan struct{})
	go func() { workers.Wait(); close(exited) }()
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("a retired source kept a worker blocked on its event queue")
	}
	if result := <-full; result.f != nil {
		t.Fatal("a stale verdict displaced an existing tuner event")
	}
}

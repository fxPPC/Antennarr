package media

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A detailed static card can have enough distinct large pictures to pass
// a count-only replay check. The many small pictures between them matter.
func TestVideoLoopsKeepsDetailedStaticSlate(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated detailed slate")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Three copies of the same eight-second encode with advancing timestamps.
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-stream_loop", "2",
		"-i", filepath.Join(dir, "detailed-slate.ts"), "-map", "0:v:0", "-c", "copy", "-f", "mpegts", "pipe:1")
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var loops VideoLoops
	exercised := false
	for len(data) >= 188 {
		loops.Push(data[:188])
		data = data[188:]
		if loops.Confirmed() {
			t.Fatalf("rejected a static card after %d repeated pictures", loops.run.count)
		}
		if loops.PeriodMS() == 8000 && loops.run.count >= 300 && loops.run.unique == len(loops.run.distinct) {
			exercised = true
		}
	}
	if !exercised {
		t.Fatal("fixture did not exercise two wraps with enough distinct large pictures")
	}
}

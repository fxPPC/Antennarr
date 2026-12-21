package media

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func mediaProbeFixture(t *testing.T, change func([]byte)) (*Gateway, string) {
	t.Helper()
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("set ANTENNARR_TEST_FIXTURES to generated fixture directory")
	}
	binary, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Fatal(e)
	}
	sample, e := os.ReadFile(filepath.Join(dir, "720.ts"))
	if e != nil {
		t.Fatal(e)
	}
	if change != nil {
		change(sample)
	}
	client := &http.Client{Transport: rt(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(sample)), Header: http.Header{"Content-Type": []string{"video/mp2t"}}, Request: r}, nil
	})}
	g, e := NewProbeGateway(client)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { g.Close() })
	return g, binary
}

func TestRealMediaProbe(t *testing.T) {
	g, binary := mediaProbeFixture(t, nil)
	result := g.Probe(context.Background(), binary, "https://authorised-fixture.example/test.ts", 3*time.Second)
	if !result.Success || result.Codec != "h264" || result.Height != 720 {
		t.Fatalf("%+v", result)
	}
	t.Logf("validated media: %+v", result)
}

// The slowly advancing AAC clock lets the input rate limiter deliver this
// source too fast, even though it has valid frames throughout.
func TestRealMediaProbeRejectsCompressedAudioClock(t *testing.T) {
	g, binary := mediaProbeFixture(t, func(sample []byte) {
		for i := 0; i+188 <= len(sample); i += 188 {
			p := sample[i : i+188]
			if int(p[1]&31)<<8|int(p[2]) != 257 {
				continue
			}
			pos, _ := clockFields(p)
			if pos == 0 {
				continue
			}
			pes := p[pos:]
			stamp := pts(pes[9:])
			shiftPES(pes[9:], stamp/2-stamp)
			if pes[7]&0x40 != 0 && pes[8] >= 10 && len(pes) >= 19 {
				dts := pts(pes[14:])
				shiftPES(pes[14:], dts/2-dts)
			}
		}
	})
	for _, duration := range []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 10 * time.Second} {
		t.Run(duration.String(), func(t *testing.T) {
			t.Parallel()
			result := g.Probe(context.Background(), binary, "https://authorised-fixture.example/test.ts", duration)
			// The fixture ends before ten seconds. Once the sustained fault
			// is known, closing the source should not wait out that sample.
			if duration == 10*time.Second && result.DurationMS >= duration.Milliseconds() {
				t.Fatalf("waited for a full sample after clock failure: %+v", result)
			}
			if kind, _ := result.FailureDetail(); result.Success || result.Reason != ClockAudioCadence || kind != "clock_drift" {
				t.Fatalf("source with overlapping AAC timestamps qualified: %+v (kind %s)", result, kind)
			}
		})
	}
}

// A check must release the upstream process and provider connection before it
// starts either local inspection process.
func TestProbeFinishesCaptureBeforeInspection(t *testing.T) {
	g, binary := mediaProbeFixture(t, nil)
	result, sample := g.captureProbeSample(context.Background(), binary, "https://fixture.example/sample.ts", 3*time.Second)
	if !result.Success || len(sample) == 0 || len(sample)%188 != 0 {
		t.Fatal(result, len(sample))
	}
	g.mu.Lock()
	connections := len(g.sessions)
	g.mu.Unlock()
	if connections != 0 {
		t.Fatalf("local inspection would overlap %d upstream copies", connections)
	}
	info, err := Inspect(context.Background(), binary, sample)
	if err != nil || info.Height != 720 {
		t.Fatal(info, err)
	}
}

// Broadcast TS can advertise audio in its PMT before an audio packet arrives.
// A short byte probe then identifies AAC but cannot discover its sample rate,
// so codec-copy remuxing fails even though the complete source is valid.
func TestMediaProbeWaitsForDelayedAudio(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("set ANTENNARR_TEST_FIXTURES to generated fixture directory")
	}
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	// Leave ample media after probing. A short finite clip can reach EOF just
	// before the sample timer on a slower CI runner, although startup worked.
	sample, err := exec.Command(binary, "-v", "error", "-stream_loop", "2", "-i", filepath.Join(dir, "720.ts"), "-c", "copy", "-f", "mpegts", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	// The synthetic fixture uses video PID 256 and audio PID 257. Keep its
	// programme tables while withholding audio beyond the old 256 KiB probe.
	var delayed []byte
	dropped := 0
	for i := 0; i+188 <= len(sample); i += 188 {
		packet := sample[i : i+188]
		pid := int(packet[1]&31)<<8 | int(packet[2])
		if pid == 257 && i < 750000 {
			dropped++
			continue
		}
		delayed = append(delayed, packet...)
	}
	if dropped == 0 || len(sample) < 1000000 {
		t.Fatal("fixture lacks enough delayed audio")
	}
	client := &http.Client{Transport: rt(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(delayed)), Header: http.Header{"Content-Type": []string{"video/mp2t"}}, Request: r}, nil
	})}
	g, err := NewProbeGateway(client)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	result := g.Probe(context.Background(), binary, "https://authorised-fixture.example/delayed.ts", 3*time.Second)
	if !result.Success || result.Codec != "h264" || result.Height != 720 {
		t.Fatalf("valid source with delayed audio rejected: %+v", result)
	}
}

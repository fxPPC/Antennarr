package stream

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTransportStartsAtDecodablePictureAndWritesCompleteFrames(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("set ANTENNARR_TEST_FIXTURES to generated fixture directory")
	}
	for _, name := range []string{"720", "mpeg2"} {
		t.Run(name, func(t *testing.T) {
			fixture, err := os.ReadFile(filepath.Join(dir, name+".ts"))
			if err != nil {
				t.Fatal(err)
			}
			// Reuse a fixture in small transport-aligned pipe reads and pause the
			// producer at exact offsets, independently of goroutine scheduling.
			requests := make(chan []byte)
			ack := make(chan bool)
			m := NewTransport(2, time.Second, func(ctx context.Context, _ string, emit func([]byte)) error {
				for {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case b := <-requests:
						emit(b)
						ack <- true
					}
				}
			})
			defer m.Close()
			first, release, err := m.Subscribe("fixture", "")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			pump := func(target int) {
				for target > 0 {
					n := min(7*tsPacket, target, len(fixture))
					if n == 0 {
						t.Fatal("short fixture")
					}
					requests <- fixture[:n]
					<-ack
					fixture = fixture[n:]
					target -= n
				}
			}
			pump(1730 * tsPacket)
			late, releaseLate, err := m.Subscribe("fixture", "")
			if err != nil {
				t.Fatal(err)
			}
			defer releaseLate()
			pump(867 * tsPacket)
			for _, reader := range []<-chan []byte{first, late} {
				var out bytes.Buffer
				for len(reader) > 0 {
					out.Write(<-reader)
				}
				if out.Len() == 0 {
					t.Fatal("viewer did not receive media")
				}
				// The producer is paused partway through a fixed-size pipe read
				// sequence. Ending here must leave a genuinely decodable file.
				cmd := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-xerror", "-threads", "1", "-i", "pipe:0", "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-")
				cmd.Stdin = &out
				if diagnostics, err := cmd.CombinedOutput(); err != nil || len(diagnostics) > 0 {
					t.Fatalf("unclean decode: %v %s", err, diagnostics)
				}
			}
		})
	}
}

func TestDecoderStartRequiresParametersBeforeIDR(t *testing.T) {
	makePES := func(nals ...byte) []byte {
		p := make([]byte, tsPacket)
		copy(p, []byte{0x47, 0x41, 0, 0x10, 0, 0, 1, 0xe0, 0, 0, 0x80, 0, 0})
		i := 13
		for _, nal := range nals {
			copy(p[i:], []byte{0, 0, 1, nal, 0xb0})
			i += 5
		}
		return p
	}
	h264 := transportFrames{videoType: 0x1b, tables: make([]byte, 2*tsPacket)}
	h264.frame = makePES(7, 8, 5)
	if h264.startTables() == nil {
		t.Fatal("rejected IDR with SPS/PPS")
	}
	h264.frame = makePES(7, 5, 8)
	if h264.startTables() != nil {
		t.Fatal("accepted IDR without preceding PPS")
	}
	// HEVC can carry its VPS/SPS/PPS once per encoder. Later IRAPs must
	// recover the same configuration without altering an existing viewer.
	var f transportFrames
	f.tables = make([]byte, 2*tsPacket)
	f.frame = makePES(32<<1, 33<<1, 34<<1, 19<<1)
	if got := f.hevcTables(); len(got) != len(f.tables) || len(f.hevcConfig) == 0 {
		t.Fatal("missing HEVC configuration")
	}
	f.frame = makePES(19 << 1)
	if got := f.hevcTables(); len(got) != 3*tsPacket || got[2*tsPacket+3]&15 != 15 {
		t.Fatal("IRAP was not preceded by the cached parameter PES")
	}
	f.frame = makePES(33<<1, 34<<1, 19<<1)
	if got := f.hevcTables(); got != nil || f.hevcConfig != nil {
		t.Fatal("mixed new and stale HEVC parameters")
	}

}

// A synthetic single black 64x48 x264 picture with HRD timing. A real broadcast
// placed the buffering-period SEI before the matching parameter sets on IDRs.
func TestH264BufferingPeriodBeforeSPS(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is required for the decoder regression")
	}
	var elementary []byte
	for _, nal := range []string{
		"0910",                 // access unit delimiter
		"06000693c6782328c080", // buffering period for SPS 0
		"6764000aacb208f602200000030020000003014c50013880271cca300f122648", // SPS 0
		"68ebccb22c",   // PPS 0, referencing SPS 0
		"060102002080", // picture timing
		"65888406bffef7d4b7ccb2ee0722b60ba8f7a29c8c81ee0c1951a27c8279", // IDR
	} {
		unit, err := hex.DecodeString(nal)
		if err != nil {
			t.Fatal(err)
		}
		elementary = append(elementary, 0, 0, 0, 1)
		elementary = append(elementary, unit...)
	}
	frame := appendConfigPES(nil, elementary, 1)
	f := transportFrames{videoType: 0x1b, frame: frame, tables: make([]byte, 2*tsPacket)}
	tables := f.startTables()
	if len(tables) <= len(f.tables) {
		t.Fatal("early buffering period did not receive decoder parameters")
	}
	decode := func(input []byte) (string, string) {
		t.Helper()
		cmd := exec.Command(ffmpeg, "-v", "error", "-xerror", "-threads", "1", "-f", "h264", "-i", "pipe:0", "-f", "framehash", "-")
		cmd.Stdin = bytes.NewReader(input)
		var out, errors bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errors
		if err := cmd.Run(); err != nil {
			t.Fatalf("decode: %v %s", err, errors.String())
		}
		var frames []string
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(line, "0,") {
				frames = append(frames, line)
			}
		}
		if len(frames) != 1 {
			t.Fatalf("expected one picture, got %d", len(frames))
		}
		return frames[0], errors.String()
	}
	before, errors := decode(videoPayload(frame))
	if !strings.Contains(errors, "non-existing SPS") {
		t.Fatalf("fixture did not exercise the buffering-period warning: %q", errors)
	}
	after, errors := decode(videoPayload(append(tables[len(f.tables):], frame...)))
	if after != before || errors != "" {
		t.Fatalf("join changed decoded picture or produced errors: %s %q", after, errors)
	}
	continuous := f.seek.prepare(bytes.Clone(frame), true)
	picture, diagnostics := decode(videoPayload(continuous))
	if picture != before || diagnostics != "" {
		t.Fatalf("continuous read changed decoded picture or produced errors: %s %q", picture, diagnostics)
	}
}

func TestFullViewerByteBudgetRecoversWhenDrained(t *testing.T) {
	var v viewer
	sub := make(chan []byte, subscriberSlots)
	data := make([]byte, 3<<20)
	if !v.offer(sub, data) || !v.offer(sub, data) || v.offer(sub, data) {
		t.Fatal("byte budget exceeded")
	}
	<-sub
	if !v.offer(sub, data) {
		t.Fatal("reader did not recover space")
	}
}

func TestHEVCConfigPESContinuesIntoOriginalPicture(t *testing.T) {
	for _, n := range []int{1, 173, 174, 175, 176, 700} {
		parameters := bytes.Repeat([]byte{0xaa}, n)
		packets := appendConfigPES(nil, parameters, 0)
		if len(packets)%tsPacket != 0 {
			t.Fatal("partial packet")
		}
		var restored []byte
		for i := 0; i < len(packets); i += tsPacket {
			p := packets[i : i+tsPacket]
			wantCC := byte((i/tsPacket - len(packets)/tsPacket) & 15)
			if p[0] != 0x47 || p[2] != 0 || (p[1]&0x40 != 0) != (i == 0) || p[3]&15 != wantCC {
				t.Fatalf("invalid TS header at %d for %d bytes", i, n)
			}
			restored = append(restored, packetPayload(p)...)
		}
		if len(restored) < 9 || int(restored[4])*256+int(restored[5]) != n+3 || !bytes.Equal(restored[9:], parameters) {
			t.Fatalf("parameter PES changed for %d bytes", n)
		}
	}
}

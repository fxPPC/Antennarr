package media

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestSpliceClockWrapAndReordering(t *testing.T) {
	var c SpliceClock
	end := uint64(clockMask - 500)
	// The last reference picture will be presented after its following B pictures.
	c.video(end, end-3000)
	c.video((end+6000)&clockMask, end)
	c.Switch()
	c.video(1000, 1000)
	if c.lastDTS != (end+9000)&clockMask || c.maxPTS != c.lastDTS {
		t.Fatalf("first replacement frame overlaps outgoing pictures: %+v", c)
	}
	c.Switch()
	c.video(12000, 2000)
	if c.lastDTS != (end+9001)&clockMask || clockDelta(c.maxPTS, c.lastDTS) != 10000 {
		t.Fatalf("replacement lost its decode lead: %+v", c)
	}
	// The clock adjustment applies equally to PCR, including a 33-bit wrap.
	pcr := []byte{255, 255, 255, 255, 255, 17}
	shiftPCR(pcr, 1)
	if !bytes.Equal(pcr, []byte{0, 0, 0, 0, 127, 17}) {
		t.Fatalf("PCR wrap or extension lost: %x", pcr)
	}
}

func TestSpliceWaitsForRandomAccessAcrossChunks(t *testing.T) {
	packet := func(pid int) []byte {
		p := make([]byte, 188)
		p[0], p[1], p[2], p[3] = 0x47, byte(pid>>8)|0x40, byte(pid), 0x30
		p[4], p[5] = 1, 0x40
		p[8], p[13], p[14] = 1, 0x80, 5
		copy(p[15:], []byte{0x21, 0, 1, 0, 1})
		return p
	}
	var c SpliceClock
	c.video(12000, 9000)
	c.Switch()
	pat := packet(0)
	earlyVideo := packet(256)
	earlyVideo[5] = 0
	audio := packet(257)
	chunk := bytes.Join([][]byte{pat, audio, earlyVideo}, nil)
	if got := c.Rewrite(chunk); !bytes.Equal(got, pat) || !c.switching {
		t.Fatal("pre-anchor media escaped")
	}
	broken := packet(256)
	broken[4] = 255
	if got := c.Rewrite(broken); len(got) != 0 || !c.switching {
		t.Fatal("invalid adaptation field accepted")
	}
	key := packet(256)
	data := bytes.Join([][]byte{key, audio}, nil)
	unchanged := bytes.Clone(data)
	got := c.Rewrite(data)
	if len(got) != len(data) || c.switching || pts(got[15:]) != 12001 || pts(got[188+15:]) != 12001 || !bytes.Equal(data, unchanged) {
		t.Fatal("keyframe, audio, or shared source buffer lost")
	}
}

// Cut in the middle of a GOP, switch to a source with no B pictures, then
// switch back. Decode the production remux to distinguish harmless packet
// PTS reordering from actual backwards presentation across either cut.
func TestRemuxSwitchesWithReorderedPictures(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated fixtures")
	}
	b, e := os.ReadFile(filepath.Join(dir, "bframes.ts"))
	if e != nil {
		t.Fatal(e)
	}
	flat, e := os.ReadFile(filepath.Join(dir, "480.ts"))
	if e != nil {
		t.Fatal(e)
	}
	// The replacement's audio clock is 100 ms later relative to its video.
	// Each source still has a regular audio cadence of its own.
	for i := 0; i+188 <= len(flat); i += 188 {
		packet := flat[i : i+188]
		if packet[1]&31 != 1 || packet[2] != 1 {
			continue
		}
		if start, _ := clockFields(packet); start != 0 {
			shiftPES(packet[start+9:], 9000)
		}
	}
	cut := func(data []byte, n int) []byte {
		for i := 0; i+188 <= len(data); i += 188 {
			p := data[i : i+188]
			if p[1]&0x5f == 0x41 && p[2] == 0 {
				if n == 0 {
					return data[:i]
				}
				n--
			}
		}
		t.Fatal("fixture too short")
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var output bytes.Buffer
	mux, e := new(MuxTimeline).Remux(ctx, "ffmpeg", func(data []byte) { output.Write(data) }, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer mux.Close()
	var clock SpliceClock
	for i, source := range [][]byte{cut(b, 45), cut(flat, 52), b} {
		if i > 0 {
			clock.Switch()
		}
		if !mux.Send(clock.Rewrite(source)) {
			t.Fatal("could not submit source")
		}
	}
	// FFmpeg buffers the tail of a live input. Wait for output well into source 3.
	for mux.OutputStats().VideoChanges < 170 {
		if ctx.Err() != nil || mux.Stopped() {
			t.Fatal("missing output from final source")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mux.Close()
	probe := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-f", "mpegts", "-show_packets", "-show_frames", "-show_entries", "packet=stream_index,dts:frame=stream_index,pts,width", "-of", "json", "pipe:0")
	probe.Stdin = &output
	data, e := probe.Output()
	if e != nil {
		t.Fatal(e)
	}
	var report struct {
		Samples []struct {
			Type  string
			Track int `json:"stream_index"`
			DTS   *int64
			PTS   *int64 `json:"pts"`
			Width int
		} `json:"packets_and_frames"`
	}
	if e = json.Unmarshal(data, &report); e != nil {
		t.Fatal(e)
	}
	type track struct {
		kind  string
		index int
	}
	last := map[track]int64{}
	var widths []int
	for _, s := range report.Samples {
		v := s.DTS
		if s.Type == "frame" {
			v = s.PTS
			if s.Width != 0 && (len(widths) == 0 || widths[len(widths)-1] != s.Width) {
				widths = append(widths, s.Width)
			}
		}
		if v == nil {
			continue
		}
		k := track{s.Type, s.Track}
		if previous, ok := last[k]; ok {
			delta := *v - previous
			// Each 48 kHz AAC-LC packet carries 1,024 samples (1,920 ticks).
			if delta <= 0 || (s.Track == 1 && delta < 1920) {
				t.Fatalf("%s %d timestamp step %d after %d", s.Type, s.Track, delta, previous)
			}
		}
		last[k] = *v
	}
	if len(last) != 4 || !slices.Equal(widths, []int{320, 854, 320}) {
		t.Fatalf("missing audio, video, or source transitions: %v %v", last, widths)
	}
}

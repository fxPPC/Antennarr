package stream

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A Plex recording seek can cut in *after* the latest IDR. A complete
// zero-exit decode alone misses the error burst before the next IDR.
func TestH264SeekBetweenKeyframes(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("set ANTENNARR_TEST_FIXTURES")
	}
	for _, name := range []string{"720", "bframes", "open-gop", "slate"} {
		t.Run(name, func(t *testing.T) {
			input, err := os.ReadFile(filepath.Join(dir, name+".ts"))
			if err != nil {
				t.Fatal(err)
			}
			var f transportFrames
			var output, original bytes.Buffer
			var seek int
			var cc int = -1
			frames := 0
			for i := 0; i < len(input); i += 7 * tsPacket {
				f.push(input[i:min(i+7*tsPacket, len(input))], func(frame, tables, cold []byte) {
					if output.Len() == 0 {
						if len(tables) == 0 {
							return
						}
						output.Write(tables)
					}
					if frames == 7 {
						seek = output.Len()
					}
					frames++
					for i := 0; i < len(frame); i += tsPacket {
						p := frame[i : i+tsPacket]
						if p[1]&31 != 1 || p[2] != 0 || p[3]&16 == 0 {
							continue
						}
						if cc >= 0 && int(p[3]&15) != (cc+1)&15 {
							t.Fatalf("video continuity %d -> %d", cc, p[3]&15)
						}
						cc = int(p[3] & 15)
					}
					output.Write(frame)
				}, func() { t.Fatal("unexpected decoder reset") })
			}
			if seek == 0 || frames < 50 {
				t.Fatalf("fixture has only %d pictures", frames)
			}
			decode := func(data []byte, strict bool) ([]byte, string) {
				args := []string{"-nostdin", "-v", "error", "-threads", "1", "-f", "mpegts", "-i", "pipe:0", "-map", "0:v:0", "-f", "framemd5", "-"}
				cmd := exec.Command("ffmpeg", args...)
				cmd.Stdin = bytes.NewReader(data)
				var diagnostics bytes.Buffer
				cmd.Stderr = &diagnostics
				decoded, err := cmd.Output()
				if err != nil || len(decoded) < 1000 || (strict && diagnostics.Len() != 0) {
					t.Fatalf("decode: %v, %d bytes, %.280s", err, len(decoded), diagnostics.String())
				}
				return decoded, diagnostics.String()
			}
			// Compare every decoded timestamp and pixel hash to the same input, cut
			// at exactly the final complete frame. Remove the extra SDT on the input.
			n := 0
			for i := 0; i+tsPacket <= len(input); i += tsPacket {
				p := input[i : i+tsPacket]
				if p[1]&0x5f == 0x41 && p[2] == 0 {
					n++
					if n > frames {
						break
					}
				}
				original.Write(p)
			}
			baseline, _ := decode(original.Bytes(), true)
			full, _ := decode(output.Bytes(), true)
			if !bytes.Equal(baseline, full) {
				t.Fatal("decoder configuration changed full playback")
			}
			partial, errs := decode(append(bytes.Clone(output.Bytes()[:2*tsPacket]), output.Bytes()[seek:]...), name == "720" || name == "slate")
			// When seeking into a B-picture run there is no reference history
			// before the cut. Reject any other error, including missing SPS/PPS,
			// slice failures, or "no frame", even when FFmpeg returned success.
			for _, line := range strings.Split(strings.TrimSpace(errs), "\n") {
				line = strings.TrimSpace(line)
				if line != "" && !strings.HasSuffix(line, "] co located POCs unavailable") &&
					!strings.HasSuffix(line, "] mmco: unref short failure") && !strings.HasPrefix(line, "Last message repeated ") {
					t.Fatalf("unexpected seek error: %s", line)
				}
			}
			// framemd5 rebases the seek output to zero. Match every returned
			// picture against the corresponding suffix, through the final one.
			hashes := func(data []byte) []string {
				var out []string
				for _, l := range strings.Split(string(data), "\n") {
					if strings.HasPrefix(l, "0,") {
						out = append(out, l[strings.LastIndex(l, ",")+1:])
					}
				}
				return out
			}
			want, got := hashes(full), hashes(partial)
			skip := len(want) - len(got)
			if skip < 1 || skip > 32 || len(got) < 50 {
				t.Fatalf("lost %d of %d frames on seek", skip, len(want))
			}
			for i, hash := range got {
				if hash != want[i+skip] {
					t.Fatalf("different picture at frame %d after seek, %d skipped", i, skip)
				}
			}
			t.Logf("%d identical frames continuously, %d identical after seek", len(want), len(got))
		})
	}
}

func TestSeekHeadersMatchCurrentPicture(t *testing.T) {
	// sps_id=0, pps_id=0 refers to sequence 0, first_mb=0 and slice_type=2.
	sps := []byte{0, 0, 1, 0x67, 100, 0, 10, 0x80}
	pps := []byte{0, 0, 1, 0x68, 0xc0}
	slice := []byte{0, 0, 1, 0x65, 0xb8}
	join := func(nals ...[]byte) []byte { return bytes.Join(nals, nil) }
	for name, bad := range map[string][]byte{
		"partial":        join(sps, slice),
		"truncated":      join([]byte{0, 0, 1, 0x68}, slice),
		"mismatched SPS": join(sps, []byte{0, 0, 1, 0x68, 0xa0}, slice),
		"mismatched PPS": join(sps, []byte{0, 0, 1, 0x68, 0x50}, slice),
		"oversized":      join(sps, bytes.Repeat([]byte{7}, 180), pps, slice),
	} {
		t.Run(name, func(t *testing.T) {
			var s seekHeaders
			if _, h := s.prefix(join(sps, pps, slice)); h != nil {
				t.Fatal("duplicated current headers")
			}
			if _, h := s.prefix(slice); len(h) == 0 {
				t.Fatal("missing current pair")
			}
			if _, h := s.prefix([]byte{0, 0, 1, 0x41, 0xb4}); len(h) > 0 {
				t.Fatal("wrong slice id received old headers")
			}
			if _, h := s.prefix(bad); len(h) > 0 {
				t.Fatal("bad configuration was accepted")
			}
			if _, h := s.prefix(slice); len(h) > 0 {
				t.Fatal("stale configuration survived an update")
			}
		})
	}
}

func TestSeekHeadersAcrossTransportBoundaries(t *testing.T) {
	aud := []byte{0, 0, 0, 1, 9, 0x30}
	slice := []byte{0, 0, 1, 0x41, 0xb8}
	params := []byte{0, 0, 0, 1, 0x67, 100, 0, 10, 0x80, 0, 0, 0, 1, 0x68, 0xc0}
	// Include a static picture smaller than its configuration, every split
	// through a slice start code and header, and metadata spanning packets.
	for n := 0; n < 400; n++ {
		var sei []byte
		if n > 0 {
			sei = append([]byte{0, 0, 1, 6}, bytes.Repeat([]byte{0x55}, n)...)
		}
		raw := bytes.Join([][]byte{aud, sei, slice}, nil)
		frame := appendConfigPES(nil, raw, 0)
		s := seekHeaders{params: params}
		got := s.prepare(frame, false)
		want := bytes.Join([][]byte{aud, params, sei, slice}, nil)
		if !bytes.Equal(videoPayload(got), want) || int(binary.BigEndian.Uint16(packetPayload(got[:tsPacket])[4:6])) != len(want)+3 {
			t.Fatalf("PES data or length changed at metadata length %d", n)
		}
		for i := tsPacket; i < len(got); i += tsPacket {
			if got[i+3]&15 != (got[i-tsPacket+3]+1)&15 {
				t.Fatalf("broken counter at metadata length %d", n)
			}
		}
	}
}

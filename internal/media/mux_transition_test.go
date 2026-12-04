package media

import (
	"bytes"
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestMuxTransitionClockKeepsBothTracksAcrossWrap(t *testing.T) {
	var clock MuxTimeline
	base := uint64(clockMask - 5000)
	first := append(outputClockPacket(false, base), outputClockPacket(true, base+3000)...)
	original := bytes.Clone(first)
	clock.Apply(first)
	if !bytes.Equal(first, original) {
		t.Fatal("cold tune changed its output timestamps")
	}
	clock.Apply(outputClockPacket(false, base+3600))
	// Outgoing video ends at base+7200, beyond the last AAC frame's end.
	clock.Next()
	audio := outputClockPacket(true, 0)
	video := outputClockPacket(false, 1800)
	// This access unit presents after its decode time (a reordered picture).
	video[11], video[12], video[18] = 0xc0, 10, 0x10
	shiftPES(video[18:], 900)
	clock.Apply(audio)
	clock.Apply(video)
	want := (base + 7200) & clockMask
	if pts(audio[13:]) != want || pts(video[13:]) != want+1800 || pts(video[18:]) != want+900 {
		t.Fatalf("timing at restart: AAC %d, video PTS %d, DTS %d, origin %d",
			pts(audio[13:]), pts(video[13:]), pts(video[18:]), want)
	}
	// This time, trailing audio carries the last samples of the old programme.
	clock.Apply(outputClockPacket(true, 12000))
	clock.Next()
	audio = outputClockPacket(true, 0)
	clock.Apply(audio)
	if pts(audio[13:]) != want+12000+1920 {
		t.Fatal("new mux overlaps the last AAC frame")
	}
}

func TestIncompleteMuxAudioNeverReachesRecorder(t *testing.T) {
	packet := func(audio, start bool) []byte {
		p := make([]byte, 188)
		p[0], p[1], p[3] = 0x47, 1, 0x10
		if audio {
			p[2] = 1
		}
		if start {
			p[1] |= 0x40
			p[6], p[7] = 1, 0xc0
			// 316 bytes follow the PES length field. This frame needs two TS packets.
			p[8], p[9] = 1, 60
		}
		return p
	}
	var audio audioPacketBuffer
	var got bytes.Buffer
	emit := func(b []byte) { got.Write(b) }
	v, start, end := packet(false, false), packet(true, true), packet(true, false)
	if !audio.push(append(bytes.Clone(v), start...), emit) || !bytes.Equal(got.Bytes(), v) {
		t.Fatal("start of an incomplete audio packet reached the recorder")
	}
	if !audio.push(v, emit) || !bytes.Equal(got.Bytes(), v) {
		t.Fatal("interleaved video changed the incomplete audio boundary")
	}
	if !audio.push(end, emit) || !bytes.Equal(got.Bytes(), bytes.Join([][]byte{v, start, v, end}, nil)) {
		t.Fatal("complete audio and interleaved video were not released in order")
	}
	// A truncated output can end between any two stdout reads.
	got.Reset()
	if !audio.push(start, emit) || audio.push(start, emit) || got.Len() != 0 {
		t.Fatal("a new PES overwrote a truncated audio frame")
	}
}

func TestRestartedMuxesShareOneStartupBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var clock MuxTimeline
		start := time.Now()
		for mux := 0; mux < 4; mux++ {
			clock.Next()
			for frame := 0; frame < 25; frame++ {
				stamp := uint64(frame * 3600)
				b := append(outputClockPacket(true, stamp), outputClockPacket(false, stamp)...)
				if err := clock.pace(context.Background(), b); err != nil {
					t.Fatal(err)
				}
			}
		}
		// 100 pictures at 25 fps: the last picture starts at 3.96 seconds.
		want := 3960*time.Millisecond - outputBurst
		if elapsed := time.Since(start); elapsed < want-time.Millisecond || elapsed > want+time.Millisecond {
			t.Fatalf("four output encoders advanced in %v; wanted %v", elapsed, want)
		}
	})
}

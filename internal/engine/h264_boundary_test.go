package engine

import (
	"bytes"
	"testing"
	"time"
)

func picturePacket(payload ...byte) []byte {
	p := make([]byte, 188)
	p[0], p[1], p[3] = 0x47, 0x41, 0x30
	p[4], p[5], p[8], p[9], p[13], p[14] = 1, 0x40, 1, 0xe0, 0x80, 5
	copy(p[20:], payload)
	return p
}

func TestH264BoundaryAcrossReads(t *testing.T) {
	key := picturePacket(0, 0, 1, 0x67, 0x64, 0, 0, 1, 0x68, 0x88, 0, 0, 1, 0x65, 0x88)
	inter := picturePacket(0, 0, 1, 0x41, 0x88)
	continuation := bytes.Clone(inter)
	continuation[1] = 1
	audio := bytes.Clone(inter)
	audio[2] = 1
	tables := bytes.Clone(inter)
	tables[1] = 0x40
	var b h264Boundary
	data := bytes.Join([][]byte{tables, key, continuation, audio}, nil)
	if got := b.push(data); !bytes.Equal(got, tables) {
		t.Fatal("incomplete outgoing picture escaped")
	}
	next := b.push(inter)
	if !bytes.Equal(next, data[188:]) {
		t.Fatal("picture or interleaved audio lost")
	}
	// A handoff must discard this partial picture. Neither a continuation
	// nor an IDR without its own SPS and PPS can start the new encoder.
	b.push(continuation)
	b = h264Boundary{needAccess: true}
	now := time.Now()
	if b.expired(now) || b.expired(now.Add(4*time.Second)) {
		t.Fatal("did not allow a full entry window")
	}
	noHeaders := picturePacket(0, 0, 1, 0x65, 0x88)
	if got := b.push(bytes.Join([][]byte{continuation, noHeaders, inter, key}, nil)); len(got) > 0 {
		t.Fatal("unqualified replacement reached output")
	}
	if !b.expired(now.Add(5 * time.Second)) {
		t.Fatal("unqualified input kept the handoff open indefinitely")
	}
	if got := b.push(bytes.Join([][]byte{inter, inter}, nil)); !bytes.Equal(got, bytes.Join([][]byte{key, inter}, nil)) {
		t.Fatal("valid replacement missing")
	}
	if b.needAccess || !b.waitSince.IsZero() {
		t.Fatal("entry wait not cleared")
	}
	if !bytes.Equal(next, data[188:]) {
		t.Fatal("previous mux input changed")
	}
}

func TestH264BoundaryBoundsMissingPictureStarts(t *testing.T) {
	key := picturePacket(0, 0, 1, 0x67, 0x64, 0, 0, 1, 0x68, 0x88, 0, 0, 1, 0x65, 0x88)
	continuation := bytes.Clone(key)
	continuation[1] = 1
	var b h264Boundary
	b.push(key)
	if got := b.push(bytes.Repeat(continuation, maxH264Picture/188+8)); len(got) != 0 || !b.needAccess || len(b.pending) != 0 {
		t.Fatal("unbounded or incomplete picture")
	}
	if got := b.push(bytes.Join([][]byte{picturePacket(0, 0, 1, 0x41, 0x88), key, key}, nil)); !bytes.Equal(got, key) {
		t.Fatal("did not resume cleanly at the next access point")
	}
}

// A replacement without a buffered keyframe can acquire its first recovery
// point during live reads. Its leading B pictures belong to the missing GOP.
func TestH264BoundaryLateOpenGOP(t *testing.T) {
	picture := func(cc, stamp byte, payload ...byte) []byte {
		p := picturePacket(payload...)
		p[3] |= cc
		copy(p[15:20], []byte{0x21, 0, 1, 0, stamp<<1 | 1})
		return p
	}
	recovery := picture(1, 20, 0, 0, 1, 0x67, 0x64, 0, 0, 1, 0x68, 0x88,
		0, 0, 1, 6, 6, 1, 0xc4, 0x80, 0, 0, 1, 0x61, 0x88)
	dependent := picture(2, 18, 0, 0, 1, 0x41, 0x88)
	audio := bytes.Clone(dependent)
	audio[2] = 1
	forward := picture(3, 24, 0, 0, 1, 0x41, 0x88)
	reordered := picture(4, 22, 0, 0, 1, 0x41, 0x88)
	b := h264Boundary{needAccess: true}
	if got := b.push(picture(0, 10, 0, 0, 1, 0x41, 0x88)); len(got) != 0 {
		t.Fatal("orphaned picture escaped before recovery")
	}
	got := b.push(bytes.Join([][]byte{recovery, dependent, audio, forward}, nil))
	if !bytes.Equal(got, bytes.Join([][]byte{recovery, audio}, nil)) {
		t.Fatal("leading picture escaped or interleaved audio was lost")
	}
	got = b.push(bytes.Join([][]byte{reordered, picture(5, 26)}, nil))
	forward[3]--
	reordered[3]--
	if !bytes.Equal(got, bytes.Join([][]byte{forward, reordered}, nil)) {
		t.Fatal("lost valid reordering or transport continuity after recovery")
	}
}

package media

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func damageFixtureTable(pid int, section string) []byte {
	b, err := hex.DecodeString(section)
	if err != nil {
		panic(err)
	}
	p := bytes.Repeat([]byte{0xff}, 188)
	p[0], p[1], p[2], p[3], p[4] = 0x47, byte(0x40|pid>>8), byte(pid), 0x10, 0
	copy(p[5:], b)
	return p
}

func TestVideoDamageRangeRequiresIndependentCompletePictures(t *testing.T) {
	pat := damageFixtureTable(0, "00b00d0001c100000001f0002ab104b2")
	pmt := damageFixtureTable(4096, "02b0170001c10000e100f0001be100f0000fe101f0002f44b9")
	pic := clockPacket(256, 18000, 9000)
	// Split the Annex B prefix of the IDR slice across two TS packets.
	idr := append([]byte(nil), pic...)
	idr[3], idr[4], idr[5] = 0x30, 153, 0x40
	copy(idr[158:], pic[4:23])
	copy(idr[177:], []byte{0, 0, 1, 0x67, 1, 0, 0, 1, 0x68, 1, 0})
	cont := append([]byte(nil), pic...)
	cont[1] &^= 0x40
	copy(cont[4:], []byte{0, 1, 0x65, 0x88})
	body := bytes.Repeat(pic, 13)
	all := bytes.Join([][]byte{pat, pmt, pic, idr, cont, body}, nil)
	start, end, ok := videoDamageRange(all)
	if !ok || start != 3*188 || end != len(all)-188 {
		t.Fatalf("got %d..%d, ok %v; wanted IDR through preceding complete PES", start, end, ok)
	}
	// The last PES is incomplete even when its first TS packet is complete.
	tail := append(append([]byte(nil), all...), cont...)
	tail = append(tail, idr[:77]...)
	if s, e, valid := videoDamageRange(tail); !valid || s != start || e != end {
		t.Fatalf("cut end moved the safe range to %d..%d, ok %v", s, e, valid)
	}

	for _, tc := range []struct {
		name string
		edit func([]byte) []byte
	}{
		{"missing tables", func(b []byte) []byte { return b[376:] }},
		{"other programme map", func(b []byte) []byte { b[15] ^= 1; return b }},
		{"other codec", func(b []byte) []byte { b[188+17] = 0x24; return b }},
		{"no independent refresh", func(b []byte) []byte { b[4*188+6] = 0x41; return b }},
		{"no in-band PPS", func(b []byte) []byte { b[3*188+185] = 0x69; return b }},
		{"too few full pictures", func(b []byte) []byte { return b[:len(b)-4*188] }},
		{"bad adaptation length", func(b []byte) []byte { b[3*188+4] = 255; return b }},
		{"bad table pointer", func(b []byte) []byte { b[4] = 255; return b }},
		{"table descriptor overrun", func(b []byte) []byte { b[188+21] = 250; return b }},
		{"oversized buffer", func(b []byte) []byte { return make([]byte, (4<<20)+1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, valid := videoDamageRange(tc.edit(append([]byte(nil), all...))); valid {
				t.Fatal("inconclusive sample accepted for a damage diagnosis")
			}
		})
	}
	// A discontinuity invalidates all previously qualified reference pictures.
	fresh := append([]byte(nil), idr...)
	fresh[5] = 0x80 // discontinuity without a random-access picture
	after := append(append([]byte(nil), all...), fresh...)
	after = append(after, body...)
	if _, _, valid := videoDamageRange(after); valid {
		t.Fatal("old IDR admitted pictures from after a discontinuity")
	}
	fresh[1] &^= 0x40
	fresh[3], fresh[4] = 0x20, 183
	after = bytes.Join([][]byte{all, fresh, body}, nil)
	if _, _, valid := videoDamageRange(after); valid {
		t.Fatal("ignored an adaptation-only discontinuity")
	}
}

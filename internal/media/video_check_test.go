package media

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func TestVideoDamageRequiresInteriorDecoderAttribution(t *testing.T) {
	for _, test := range []struct {
		name    string
		at      int
		context string
		level   int
		want    bool
	}{
		{"opening", 5, "h264", 16, false}, {"tail", 14, "h264", 16, false},
		{"transport diagnostic", 7, "mpegts", 16, false}, {"warning", 7, "h264", 24, false},
		{"decoder error", 7, "h264", 16, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			frames := make([]sampledFrame, 16)
			for i := range frames {
				frames[i].Kind = "video"
				frames[i].Position = strconv.Itoa(i * 188)
			}
			frames[2].Key = 1
			frames[test.at].Logs = []sampledDecoderLog{{Level: test.level, Context: test.context, Message: "[h264 @ 0x1234] error while decoding MB 6 12, bytestream -8"}}
			if got := hasInteriorVideoDamage(frames, 2*188); got != test.want {
				t.Fatalf("got %t, want %t", got, test.want)
			}
			frames[test.at].Logs[0].Message = "[h264 @ 0x5678] decode_slice_header error"
			if got := hasInteriorVideoDamage(frames, 2*188); got != test.want {
				t.Fatalf("slice header damage got %t, want %t", got, test.want)
			}
			if hasInteriorVideoDamage(frames, 3*188) {
				t.Fatal("an unrelated keyframe established a decoder anchor")
			}
		})
	}
}

func TestVideoDamageIgnoresOptionalMetadataErrors(t *testing.T) {
	for _, diagnostic := range []string{"[h264 @ 0x1234] SEI type 5 size 16 truncated at 1", "non-existing PPS referenced", "mmco: unref short failure", "error reading optional user data"} {
		if damagedVideoPicture([]sampledDecoderLog{{Context: "h264", Level: 16, Message: diagnostic}}) {
			t.Fatalf("non-picture message classified as damage: %q", diagnostic)
		}
	}
}

func TestVideoDamageRequiresConfirmedPictureLoss(t *testing.T) {
	missing := sampledDecoderLog{16, "h264", "[h264 @ 0x1234] reference picture missing during reorder"}
	replacement := sampledDecoderLog{16, "h264", "Missing reference picture, default is 65564"}
	hidden := "[h264 @ 0x1234] concealing 60 DC, 60 AC, 60 MV errors in P frame\n"
	for _, tc := range []struct {
		name string
		logs []sampledDecoderLog
		want bool
	}{
		{"concealed slice", []sampledDecoderLog{{32, "h264", hidden}}, true},
		{"one motion vector", []sampledDecoderLog{{32, "h264", "concealing 0 DC, 0 AC, 1 MV errors in B frame"}}, true},
		{"no concealed blocks", []sampledDecoderLog{{32, "h264", "concealing 0 DC, 0 AC, 0 MV errors in I frame"}}, false},
		{"transport message", []sampledDecoderLog{{32, "mpegts", hidden}}, false},
		{"metadata", []sampledDecoderLog{{32, "h264", "user data: " + hidden}}, false},
		{"unrelated severity", []sampledDecoderLog{{24, "h264", hidden}}, false},
		{"partial report", []sampledDecoderLog{{32, "h264", "concealing 60 DC, 60 AC,"}}, false},
		{"missing alone", []sampledDecoderLog{missing, missing}, false},
		{"replacement alone", []sampledDecoderLog{replacement}, false},
		{"unconfirmed", []sampledDecoderLog{missing, {16, "h264", "Missing reference picture, default is unknown"}}, false},
		{"substituted reference", []sampledDecoderLog{missing, replacement}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := damagedVideoPicture(tc.logs); got != tc.want {
				t.Fatalf("got %t, want %t", got, tc.want)
			}
		})
	}
}

func TestVideoDamageMarginsRequirePositionedVideo(t *testing.T) {
	frames := make([]sampledFrame, 8)
	for i := range frames {
		frames[i] = sampledFrame{Kind: "video", Position: strconv.Itoa(i * 188)}
	}
	frames[0].Key = 1
	frames[4].Logs = []sampledDecoderLog{{32, "h264", "concealing 60 DC, 60 AC, 60 MV errors in P frame"}}
	if !hasInteriorVideoDamage(frames, 0) {
		t.Fatal("missed an interior picture at the minimum margins")
	}
	for _, i := range []int{2, 6} {
		for _, invalid := range []sampledFrame{{Kind: "audio", Position: "376"}, {Kind: "video", Position: "N/A"}} {
			changed := append([]sampledFrame(nil), frames...)
			changed[i] = invalid
			if hasInteriorVideoDamage(changed, 0) {
				t.Fatal("unrelated data counted towards the video margin")
			}
		}
	}
}

func TestOptionalVideoDamageBudgetPreservesClockPriority(t *testing.T) {
	// Set the gate under the same live permit as the worker and restore it
	// without sleeping. A due clock investigation must remain admissible.
	livePresentationSlot <- struct{}{}
	previous := nextDamageAdmission
	nextDamageAdmission = time.Now().Add(time.Hour)
	<-livePresentationSlot
	defer func() {
		livePresentationSlot <- struct{}{}
		nextDamageAdmission = previous
		<-livePresentationSlot
	}()
	if TryLiveVideoCheck(false, true) != nil {
		t.Fatal("an optional check ran during the shared cooldown")
	}
	clock := TryLiveVideoCheck(true, false)
	if clock == nil {
		t.Fatal("optional damage budget blocked a clock investigation")
	}
	clock(context.Background(), "", nil)
}

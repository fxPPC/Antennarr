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
		if damagedVideoSlice(diagnostic) {
			t.Fatalf("non-picture message classified as damage: %q", diagnostic)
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

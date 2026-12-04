package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"time"
)

const ClockVideoPresentation = "video presentation timestamps repeatedly move backwards"

var ErrVideoPresentation = errors.New(ClockVideoPresentation)

// Only a decoder can tell whether reordered packets were presented correctly.
// This cheap signal merely decides when a bounded local sample is worth decoding.
func suspectPacketOrder(stamp, previous uint64) bool {
	delta := clockDelta(stamp, previous)
	return delta <= -10800 && delta > -90000
}

// Presentation clocks can restart at an explicitly signalled discontinuity.
// Confirm faults within a single run. A shortened sample may be inconclusive.
func latestPresentationRun(sample []byte) []byte {
	for i := len(sample)/188*188 - 188; i >= 0; i -= 188 {
		p := sample[i : i+188]
		if p[0] == 0x47 && p[1]&0x9f == 1 && p[2] == 0 && p[3]&0x20 != 0 && p[4] >= 1 && p[5]&0x80 != 0 {
			return sample[i:]
		}
	}
	return sample
}

func hasPresentationHint(sample []byte) bool {
	var last uint64
	seen, reversals := false, 0
	for i := 0; i+188 <= len(sample); i += 188 {
		p := sample[i : i+188]
		if p[0] != 0x47 || p[1]&0x9f != 1 || p[2] != 0 {
			continue
		}
		start, _ := clockFields(p)
		if start == 0 {
			continue
		}
		if p[3]&0x20 != 0 && p[4] > 0 && p[5]&0x80 != 0 {
			seen = false
			reversals = 0
		}
		stamp := pts(p[start+9:])
		if seen && suspectPacketOrder(stamp, last) {
			reversals++
			if reversals >= 3 {
				return true
			}
		}
		last, seen = stamp, true
	}
	return false
}

type sampledFrame struct {
	Kind string `json:"media_type"`
	Key  int    `json:"key_frame"`
	PTS  *int64 `json:"pts"`
}

func decodedRewinds(frames []sampledFrame) bool {
	var last uint64
	started, seen := false, false
	count, reversals, third := 0, 0, 0
	for _, f := range frames {
		if f.Kind != "video" {
			continue
		}
		if f.Key == 1 {
			started = true
		}
		if !started || f.PTS == nil {
			continue
		}
		stamp := uint64(*f.PTS)
		if seen {
			delta := clockDelta(stamp, last)
			if delta <= -90000 || delta >= 90000 {
				count, reversals, third = 0, 0, 0
			}
			// Ignore the decoder's opening pictures. Require substantial repeated
			// reversals and two later frames, so truncated tail flushing cannot decide.
			if count >= 4 && delta <= -1800 && delta > -90000 {
				reversals++
				if reversals == 3 {
					third = count
				}
			}
			if count >= 12 && reversals >= 3 && count >= third+2 {
				return true
			}
		}
		seen, last = true, stamp
		count++
	}
	return false
}

// At most two jobs in this process may request additional frame decoding;
// ordinary startup inspection remains available when all slots are in use.
var presentationSlots = make(chan struct{}, 2)

// Reuse the existing stream-inspection process for suspect startup samples. If
// frame inspection is inconclusive, the usual stream and decode checks still run.
func sampleInfo(ctx context.Context, binary string, sample []byte) (Info, error) {
	if len(sample) <= 4<<20 {
		clockRun := latestPresentationRun(sample)
		if !hasPresentationHint(clockRun) {
			return inspectStreams(ctx, binary, sample, inspectMetadata)
		}
		select {
		case presentationSlots <- struct{}{}:
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			info, err := inspectStreams(c, binary, clockRun, inspectStreamFrames)
			cancel()
			<-presentationSlots
			if err == nil || errors.Is(err, ErrVideoPresentation) || ctx.Err() != nil {
				return info, err
			}
		default:
		}
	}
	return inspectStreams(ctx, binary, sample, inspectMetadata)
}

// PresentationRewinds checks only the existing source bytes, once. An incomplete
// GOP, decoder timeout, or busy inspector is inconclusive and preserves the feed.
func PresentationRewinds(ctx context.Context, binary string, sample []byte) bool {
	if binary == "" || len(sample) == 0 || len(sample) > 4<<20 {
		return false
	}
	select {
	case presentationSlots <- struct{}{}:
		defer func() { <-presentationSlots }()
	default:
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err := inspectStreams(ctx, binary, latestPresentationRun(sample), inspectVideoFrames)
	return errors.Is(err, ErrVideoPresentation)
}

type inspectMode int

const (
	inspectMetadata inspectMode = iota
	inspectStreamFrames
	inspectVideoFrames
)

// FFprobe reads at most 128 packets when frame evidence is requested. Its
// MPEG-TS input is a local pipe. The 16 KiB output cap protects the inspector
// from excess metadata and a partial result cannot condemn a source.
func inspectStreams(ctx context.Context, binary string, sample []byte, mode inspectMode) (Info, error) {
	args := []string{"-v", "error", "-threads", "1"}
	entries := "stream=codec_type,codec_name,width,height"
	if mode == inspectVideoFrames {
		// Audio is already qualified in a running feed. Reading video packets
		// only leaves enough decoded pictures after a mid-GOP sample start.
		args = append(args, "-select_streams", "v:0")
	}
	if mode != inspectMetadata {
		args = append(args, "-skip_idct", "all", "-skip_loop_filter", "all", "-read_intervals", "%+#128", "-show_frames")
		entries += ":frame=media_type,key_frame,pts:frame_side_data="
	}
	args = append(args, "-show_streams", "-show_entries", entries, "-of", "json=compact=1", "-protocol_whitelist", "pipe", "-f", "mpegts", "-i", "pipe:0")
	cmd := exec.CommandContext(ctx, ProbeBinary(binary), args...)
	cmd.Stdin = bytes.NewReader(sample)
	var out processDiagnostic
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return Info{}, ctx.Err()
		}
		return Info{}, errors.New("media inspection failed")
	}
	var rows struct {
		Streams []struct {
			Type          string `json:"codec_type"`
			Codec         string `json:"codec_name"`
			Width, Height int
		}
		Frames []sampledFrame
	}
	if err := json.Unmarshal(out.data, &rows); err != nil {
		return Info{}, errors.New("invalid media inspection")
	}
	var info Info
	for _, s := range rows.Streams {
		switch s.Type {
		case "video":
			info.Codec, info.Width, info.Height = s.Codec, s.Width, s.Height
		case "audio":
			info.AudioCodec = s.Codec
		}
	}
	if info.Codec == "" || (mode != inspectVideoFrames && info.AudioCodec == "") {
		return info, errors.New("video or audio missing")
	}
	if info.Codec == "h264" && decodedRewinds(rows.Frames) {
		return info, ErrVideoPresentation
	}
	return info, nil
}

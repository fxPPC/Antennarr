package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"time"
)

const presentationRewindTicks = 1800 // 20 ms on the MPEG-TS 90 kHz clock

const ClockVideoPresentation = "video presentation timestamps repeatedly move backwards"

var ErrVideoPresentation = errors.New(ClockVideoPresentation)

// Only a decoder can tell whether reordered packets were presented correctly.
// This cheap signal merely decides when a bounded local sample is worth decoding.
func suspectPacketOrder(stamp, previous uint64) bool {
	delta := clockDelta(stamp, previous)
	// Short rewinds can span several pictures at broadcast frame rates. Use
	// the same minimum as decoder confirmation; legitimate B-picture
	// reordering here only requests a bounded check.
	return delta <= -presentationRewindTicks && delta > -90000
}

// Clean constant-rate B pictures commonly move backwards by whole frame
// intervals. Confirm these at startup and then once per minute. Off-grid
// reversals can indicate a changed source and keep the usual live cadence.
// Both hints still need real decoded evidence before a source can be rejected.
type livePresentationHints struct {
	regularCount int
	nextRegular  time.Time
}

func (h *livePresentationHints) observe(stamp, previous uint64, dtsStep int64, now time.Time) bool {
	if !suspectPacketOrder(stamp, previous) {
		return false
	}
	if dtsStep <= 0 || dtsStep > 90000 {
		return true
	}
	back := -clockDelta(stamp, previous)
	remainder := back % dtsStep
	// Allow rounding of fractional frame intervals and millisecond input clocks.
	if min(remainder, dtsStep-remainder) > max(1, dtsStep/8) {
		return true
	}
	if now.Before(h.nextRegular) {
		return false
	}
	h.regularCount++
	if h.regularCount == 3 {
		h.regularCount = 0
		h.nextRegular = now.Add(time.Minute)
	}
	return true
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

type sampledDecoderLog struct {
	Level   int    `json:"level"`
	Context string `json:"context"`
	Message string `json:"message"`
}

type sampledFrame struct {
	Kind     string              `json:"media_type"`
	Key      int                 `json:"key_frame"`
	PTS      *int64              `json:"pts"`
	Position string              `json:"pkt_pos"`
	Logs     []sampledDecoderLog `json:"logs"`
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
			if count >= 4 && delta <= -presentationRewindTicks && delta > -90000 {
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

// Admission and live playback each have one process-wide decoder slot. A
// burst of background probes cannot consume a live tuner's capacity.
var admissionPresentationSlot = make(chan struct{}, 1)
var livePresentationSlot = make(chan struct{}, 1)

// Reuse the existing stream-inspection process for suspect startup samples. If
// frame inspection is inconclusive, the usual stream and decode checks still run.
func sampleInfo(ctx context.Context, binary string, sample []byte) (Info, error) {
	if len(sample) <= 4<<20 {
		clockRun := latestPresentationRun(sample)
		if !hasPresentationHint(clockRun) {
			return inspectStreams(ctx, binary, sample, inspectMetadata)
		}
		select {
		case admissionPresentationSlot <- struct{}{}:
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			info, err := inspectStreams(c, binary, clockRun, inspectStreamFrames)
			cancel()
			<-admissionPresentationSlot
			if err == nil || errors.Is(err, ErrVideoPresentation) || ctx.Err() != nil {
				return info, err
			}
		default:
		}
	}
	return inspectStreams(ctx, binary, sample, inspectMetadata)
}

type inspectMode int

const (
	inspectMetadata inspectMode = iota
	inspectStreamFrames
	inspectVideoFrames
	inspectDamageFrames
	inspectClockAndDamage
)

// FFprobe reads at most 128 packets when frame evidence is requested. Its
// MPEG-TS input is a local pipe. JSON is capped at 16 KiB, or 32 KiB when
// per-picture severity is included. An incomplete result cannot condemn a feed.
func inspectStreams(ctx context.Context, binary string, sample []byte, mode inspectMode) (Info, error) {
	args := []string{"-v", "error", "-threads", "1"}
	entries := "stream=codec_type,codec_name,width,height"
	damageStart := -1
	if mode == inspectDamageFrames || mode == inspectClockAndDamage {
		start, end, ok := videoDamageRange(sample)
		if ok {
			damageStart, sample = start, sample[:end]
		} else if mode == inspectDamageFrames {
			return Info{}, nil
		}
	}
	if mode >= inspectVideoFrames {
		// Audio is already qualified in a running feed. Reading video packets
		// only leaves enough decoded pictures after a mid-GOP sample start.
		args = append(args, "-select_streams", "v:0")
	}
	if mode != inspectMetadata {
		args = append(args, "-skip_idct", "all", "-skip_loop_filter", "all", "-read_intervals", "%+#128", "-show_frames")
		entries += ":frame=media_type,key_frame,pts:frame_side_data="
	}
	if damageStart >= 0 {
		// H.264 can conceal a lost slice without emitting an error. FFprobe
		// attributes the concealment count to a frame at AV_LOG_INFO. Keep
		// raw messages local and apply the same output limit as before.
		args = append(args, "-show_log", "32")
		entries += ":frame=pkt_pos:log=level,context,message"
	}
	args = append(args, "-show_streams", "-show_entries", entries, "-of", "json=compact=1", "-protocol_whitelist", "pipe", "-f", "mpegts", "-i", "pipe:0")
	cmd := exec.CommandContext(ctx, ProbeBinary(binary), args...)
	cmd.Stdin = bytes.NewReader(sample)
	var out processDiagnostic
	if damageStart >= 0 {
		out.limit = 32 << 10
	}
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
	if info.Codec == "" || (mode < inspectVideoFrames && info.AudioCodec == "") {
		return info, errors.New("video or audio missing")
	}
	if mode != inspectDamageFrames && info.Codec == "h264" && decodedRewinds(rows.Frames) {
		return info, ErrVideoPresentation
	}
	if damageStart >= 0 && info.Codec == "h264" && hasInteriorVideoDamage(rows.Frames, damageStart) {
		return info, errDamagedPicture
	}
	return info, nil
}

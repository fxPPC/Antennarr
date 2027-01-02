package media

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const VideoDecodeDamage = "source video repeatedly failed to decode"

var errDamagedPicture = errors.New("decoder reported damage inside an independent video sample")

type VideoIssue int

const (
	VideoOK VideoIssue = iota
	VideoRewind
	VideoDamaged
)

// The live slot serialises access to this deadline. After an optional damage
// check, leave at least nine times its wall duration for other work. CPU use
// stays bounded across tuners; clock checks retain their existing priority.
var nextDamageAdmission time.Time

// TryLiveVideoCheck reserves the slot before copying any replay buffers.
// Invoke an admitted check exactly once, even if the feed is then cancelled.
func TryLiveVideoCheck(presentation, damage bool) func(context.Context, string, []byte) VideoIssue {
	select {
	case livePresentationSlot <- struct{}{}:
	default:
		return nil
	}
	if !presentation && (!damage || time.Now().Before(nextDamageAdmission)) {
		<-livePresentationSlot
		return nil
	}
	return func(ctx context.Context, binary string, sample []byte) VideoIssue {
		started := time.Now()
		defer func() {
			if damage && !presentation {
				now := time.Now()
				nextDamageAdmission = now.Add(9 * now.Sub(started))
			}
			<-livePresentationSlot
		}()
		if ctx.Err() != nil || binary == "" || len(sample) == 0 || len(sample) > 4<<20 {
			return VideoOK
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		mode := inspectVideoFrames
		if damage {
			mode = inspectDamageFrames
			if presentation {
				mode = inspectClockAndDamage
			}
		}
		_, err := inspectStreams(ctx, binary, latestPresentationRun(sample), mode)
		switch {
		case errors.Is(err, ErrVideoPresentation):
			return VideoRewind
		case errors.Is(err, errDamagedPicture):
			return VideoDamaged
		default:
			return VideoOK
		}
	}
}

// Log records are decoder-attributed, not a count of separate incidents. Only
// one interior picture is needed as evidence for this entire sample. The tuner
// still requires a later independently affected sample to replace the source.
func hasInteriorVideoDamage(frames []sampledFrame, start int) bool {
	pictures, suspect := 0, 0
	for _, f := range frames {
		pos, err := strconv.Atoi(f.Position)
		if err != nil || f.Kind != "video" || pos < start {
			continue
		}
		if pos == start && f.Key == 1 {
			pictures, suspect = 1, 0
			continue
		}
		if pictures == 0 || pos == start {
			continue
		}
		// Only positioned video pictures can establish the margins on
		// either side of the fault. B pictures need not be in packet order.
		pictures++
		if suspect > 0 && pictures >= suspect+3 {
			return true
		}
		if suspect == 0 && pictures >= 5 && damagedVideoPicture(f.Logs) {
			suspect = pictures
		}
	}
	return false
}

var concealedBlocks = regexp.MustCompile(`^concealing ([0-9]{1,9}) DC, ([0-9]{1,9}) AC, ([0-9]{1,9}) MV errors in [IPB] frame$`)

func damagedVideoPicture(logs []sampledDecoderLog) bool {
	var missing, substituted bool
	for _, d := range logs {
		if d.Context != "h264" {
			continue
		}
		message := strings.TrimSpace(d.Message)
		if strings.HasPrefix(message, "[h264 @ ") {
			_, message, _ = strings.Cut(message, "] ")
		}
		switch d.Level {
		case 16: // AV_LOG_ERROR
			if damagedVideoSlice(message) {
				return true
			}
			if message == "reference picture missing during reorder" {
				missing = true
			}
			if id, ok := strings.CutPrefix(message, "Missing reference picture, default is "); ok {
				if _, err := strconv.ParseUint(id, 10, 32); err == nil {
					substituted = true
				}
			}
		case 32: // AV_LOG_INFO
			if counts := concealedBlocks.FindStringSubmatch(message); counts != nil {
				for _, count := range counts[1:] {
					if strings.Trim(count, "0") != "" {
						return true
					}
				}
			}
		}
	}
	// A reference warning alone can occur at a join. Require both the
	// missing reference and its substitution on the same interior frame.
	return missing && substituted
}

// FFmpeg can report optional SEI metadata at error severity while decoding
// every pixel correctly. Admit only decoder messages about picture data.
func damagedVideoSlice(message string) bool {
	for _, prefix := range []string{
		"error while decoding MB ", "cabac decode of qscale diff failed at ",
		"corrupted macroblock ", "left block unavailable for requested intra",
		"top block unavailable for requested intra", "decode_slice_header error",
	} {
		if strings.HasPrefix(message, prefix) {
			return true
		}
	}
	return false
}

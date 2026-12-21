package media

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type Info struct {
	AudioCodec    string
	Codec         string
	Width, Height int
}

// ProbeBinary keeps the inspector paired with the configured FFmpeg distribution.
func ProbeBinary(binary string) string {
	name := "ffprobe"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(binary), name)
}

// Inspect and decode a small in-memory sample. This does not encode the output.
func Inspect(ctx context.Context, binary string, sample []byte) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	info, err := sampleInfo(ctx, binary, sample)
	if err != nil {
		return info, err
	}
	// Audio and video each get one decoder thread; filter graphs use one thread each.
	decode := exec.CommandContext(ctx, binary, "-nostdin", "-hide_banner", "-v", "error", "-filter_threads", "1", "-filter_complex_threads", "1", "-threads", "1", "-noautorotate", "-f", "mpegts", "-i", "pipe:0", "-map", "0:v:0", "-map", "0:a:0", "-threads", "1", "-frames:v", "1", "-t", "2", "-progress", "pipe:1", "-f", "null", "-")
	decode.Stdin = bytes.NewReader(sample)
	progress, decodeErr := decode.Output()
	frames := 0
	for _, line := range strings.Split(string(progress), "\n") {
		if value, ok := strings.CutPrefix(line, "frame="); ok {
			n, _ := strconv.Atoi(strings.TrimSpace(value))
			if n > frames {
				frames = n
			}
		}
	}
	if decodeErr != nil || frames < 1 {
		if ctx.Err() != nil {
			return info, ctx.Err()
		}
		return info, errors.New("sample could not be decoded")
	}
	return info, nil
}

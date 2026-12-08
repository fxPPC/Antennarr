package media

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// A deployment may select its installed FFmpeg directory. Only the named media
// binaries from that directory are executable through this setting.
var mediaToolPath = regexp.MustCompile(`(?i)^(?:[^[:cntrl:]]*[/\\])?ffmpeg(?:\.exe)?$`)

// ResolveFFmpeg checks the selected executable and its companion before either is run.
func ResolveFFmpeg(configured string) (string, error) {
	name := filepath.Base(configured)
	if len(configured) > 4096 || !mediaToolPath.MatchString(configured) ||
		(!strings.EqualFold(name, "ffmpeg") && !strings.EqualFold(name, "ffmpeg.exe")) ||
		(!filepath.IsAbs(configured) && configured != name) {
		return "", errors.New("FFmpeg unavailable: use the full path to the FFmpeg executable")
	}
	binary, err := exec.LookPath(configured)
	if err != nil {
		return "", fmt.Errorf("FFmpeg unavailable: %w", err)
	}
	binary, err = filepath.Abs(binary)
	if err != nil {
		return "", err
	}
	if _, err := exec.LookPath(ProbeBinary(binary)); err != nil {
		return "", fmt.Errorf("FFprobe unavailable beside FFmpeg: %w", err)
	}
	return binary, nil
}

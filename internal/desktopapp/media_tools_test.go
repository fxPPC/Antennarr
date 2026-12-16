//go:build darwin || windows

package desktopapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopRejectsInvalidMediaOverrideBeforeStartup(t *testing.T) {
	t.Setenv("ANTENNARR_FFMPEG", filepath.Join(t.TempDir(), "other-tool"))
	t.Setenv("PATH", os.Getenv("PATH"))
	err := new(session).start(true, nil)
	if err == nil || !strings.Contains(err.Error(), "full path to the FFmpeg executable") {
		t.Fatalf("expected the FFmpeg override validation error, got %v", err)
	}
}

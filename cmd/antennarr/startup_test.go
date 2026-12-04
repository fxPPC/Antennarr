package main

import (
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestStartupReason(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{{&os.PathError{Op: "mkdir", Path: "/data/config", Err: syscall.EACCES}, "permission denied"}, {syscall.EROFS, "read-only"}, {syscall.ENOSPC, "full"}, {&json.SyntaxError{}, "JSON"}} {
		if got := startupReason(tc.err); !strings.Contains(got, tc.want) {
			t.Fatalf("got %q want %q", got, tc.want)
		}
	}
}

func TestCatalogueStartupReasons(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA query_only = ON"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE example(id INTEGER)"); err == nil || !strings.Contains(startupReason(err), "catalogue is read-only") {
		t.Fatalf("expected a read-only catalogue diagnostic, got %v", err)
	}
	missing, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "absent", "catalogue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer missing.Close()
	if err = missing.Ping(); err == nil || !strings.Contains(startupReason(err), "cannot open the catalogue") {
		t.Fatalf("expected a database directory diagnostic, got %v", err)
	}
}

func TestDataDirectoryHonoursOverridesAndAppDefaults(t *testing.T) {
	t.Setenv("ANTENNARR_DATA", "relative appdata")
	expected, err := filepath.Abs("relative appdata")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := dataDirectory(); err != nil || got != expected {
		t.Fatal(got, err)
	}
	t.Setenv("ANTENNARR_DATA", "")
	home := t.TempDir()
	expected = "/data"
	switch runtime.GOOS {
	case "darwin":
		t.Setenv("HOME", home)
		expected = filepath.Join(home, "Library", "Application Support", "Antennarr Beta")
	case "windows":
		t.Setenv("LOCALAPPDATA", home)
		expected = filepath.Join(home, "Antennarr Beta")
	}
	if got, err := dataDirectory(); err != nil || got != expected {
		t.Fatal(got, err)
	}
}

func TestInstalledMediaRequiresCompanionProbe(t *testing.T) {
	dir := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	binary := filepath.Join(dir, "ffmpeg"+ext)
	t.Setenv("ANTENNARR_FFMPEG", binary)
	if _, err := ffmpegBinary(); err == nil || !strings.Contains(err.Error(), "FFmpeg unavailable") {
		t.Fatal("missing FFmpeg", err)
	}
	if err := os.WriteFile(binary, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ffmpegBinary(); err == nil || !strings.Contains(err.Error(), "FFprobe unavailable") {
		t.Fatal("missing FFprobe", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ffprobe"+ext), nil, 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := ffmpegBinary(); err != nil || got != binary {
		t.Fatal(got, err)
	}
}

func TestConfiguredMediaRejectsUnexpectedExecutables(t *testing.T) {
	for _, path := range []string{filepath.Join(t.TempDir(), "another-tool"), filepath.Join("relative", "ffmpeg"), "ffmpeg -version", strings.Repeat("a", 4097)} {
		t.Setenv("ANTENNARR_FFMPEG", path)
		if _, err := ffmpegBinary(); err == nil || !strings.Contains(err.Error(), "full path") {
			t.Fatal("unexpected media executable was accepted")
		}
	}
}

func TestCatalogueStartupLog(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "database")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antennarr.db"), bytes.Repeat([]byte("private database contents"), 32), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := catalog.OpenWithDefaults(root)
	if err == nil {
		store.Close()
		t.Fatal("opened invalid SQLite database")
	}
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(previous)
	startupError("catalogue unavailable", root, errors.Join(err, &os.PathError{Op: "open", Path: "private filename", Err: syscall.EACCES}))
	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record["stage"] != "enable WAL" || record["sqlite_code"] != float64(26) || record["errno"] != float64(syscall.EACCES) || strings.Contains(buf.String(), "private filename") || strings.Contains(buf.String(), "private database contents") {
		t.Fatalf("unexpected startup log: %s", buf.String())
	}
}

func TestSilentRuntimeStillExplainsStartupFailure(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANTENNARR_DATA", root)
	c, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	c.Settings.LoggingLevel = "none"
	if err := config.Save(root, c); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTENNARR_PORT_RANGE", "40000-40003")
	// Startup validates the bundled files but never executes them in this case.
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if err := os.WriteFile(filepath.Join(root, name+ext), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ANTENNARR_FFMPEG", filepath.Join(root, "ffmpeg"+ext))
	previous := slog.Default()
	defer slog.SetDefault(previous)
	var buf bytes.Buffer
	if _, err := run(context.Background(), &buf, nil); !errors.Is(err, errServerStopped) {
		t.Fatal("invalid port configuration did not stop startup", err)
	}
	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil || record["msg"] != "invalid tuner listener configuration" || record["level"] != "ERROR" {
		t.Fatalf("missing startup diagnostic: %q", buf.String())
	}
}

package desktopapp

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunningLogRotatesOnAllPlatformsAndRecoversFromBlockedRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desktop.log")
	var fallback bytes.Buffer
	log := newDesktopLog(path, &fallback, false)
	defer log.Close()
	log.limit = 8
	write := func(s string) {
		t.Helper()
		if n, err := io.WriteString(log, s); err != nil || n != len(s) {
			t.Fatal(n, err)
		}
	}
	check := func(p, want string) {
		t.Helper()
		got, err := os.ReadFile(p)
		if err != nil || string(got) != want {
			t.Fatalf("got %q, want %q: %v", got, want, err)
		}
	}
	write("first\n")
	write("second\n")
	check(path+".old", "first\n")
	check(path, "second\n")
	if err := os.Remove(path + ".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".old", 0700); err != nil {
		t.Fatal(err)
	}
	write("third\n")
	write("fourth\n")
	if !strings.HasSuffix(fallback.String(), "third\nfourth\n") || strings.Count(fallback.String(), "could not write") != 1 {
		t.Fatal(fallback.String())
	}
	if err := os.Remove(path + ".old"); err != nil {
		t.Fatal(err)
	}
	log.retryAfter = time.Time{}
	write("fifth\n")
	check(path+".old", "second\n")
	check(path, "fifth\n")
	write("sixth\n")
	check(path+".old", "fifth\n")
}

func TestHeadlessLogConcurrentWritesAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desktop.log")
	var stderr bytes.Buffer
	log := newDesktopLog(path, &stderr, true)
	var writers sync.WaitGroup
	for range 8 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for range 25 {
				_, _ = io.WriteString(log, "one record\n")
			}
		}()
	}
	writers.Wait()
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || strings.Count(string(got), "one record\n") != 200 || !bytes.Equal(got, stderr.Bytes()) {
		t.Fatal("lost or duplicated records", err)
	}
	if _, err := log.Write(nil); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
}

func TestUnavailableLogAtLaunchRecovers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desktop.log")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	var fallback bytes.Buffer
	log := newDesktopLog(path, &fallback, false)
	defer log.Close()
	if _, err := io.WriteString(log, "failed import\n"); err != nil || !strings.Contains(fallback.String(), "failed import") {
		t.Fatal("first write did not reach stderr", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	log.retryAfter = time.Now().Add(-time.Second)
	if _, err := io.WriteString(log, "recovered\n"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "recovered\n" {
		t.Fatal("log file did not recover", err)
	}
}

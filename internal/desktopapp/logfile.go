package desktopapp

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

const desktopLogLimit = 2 << 20

// desktopLog owns the file handle on both desktop platforms. Keeping the child
// attached to a writer also lets it keep running if the disk fills mid-session.
type desktopLog struct {
	mu         sync.Mutex
	path       string
	file       *os.File
	size       int64
	limit      int64
	retryAfter time.Time
	stderr     io.Writer
	headless   bool
	closed     bool
}

func openDesktopLog(path string, stderr io.Writer, headless bool) (*desktopLog, error) {
	l := &desktopLog{path: path, limit: desktopLogLimit, stderr: stderr, headless: headless}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *desktopLog) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.file, l.size = f, info.Size()
	return nil
}

func (l *desktopLog) writeFile(p []byte) error {
	if l.file == nil {
		if err := l.open(); err != nil {
			return err
		}
	}
	if l.size > 0 && l.size+int64(len(p)) > l.limit {
		// Windows needs the old handle closed before renaming its file.
		err := l.file.Close()
		l.file = nil
		if err != nil {
			return err
		}
		if err := os.Rename(l.path, l.path+".old"); err != nil {
			return err
		}
		if err := l.open(); err != nil {
			return err
		}
	}
	n, err := l.file.Write(p)
	l.size += int64(n)
	return err
}

func (l *desktopLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, os.ErrClosed
	}
	if l.headless {
		_, _ = l.stderr.Write(p)
	}
	now := time.Now()
	if !now.Before(l.retryAfter) {
		if err := l.writeFile(p); err == nil {
			l.retryAfter = time.Time{}
			return len(p), nil
		}
		if l.file != nil {
			l.file.Close()
			l.file = nil
		}
		if l.retryAfter.IsZero() {
			fmt.Fprintln(l.stderr, "Antennarr could not write desktop.log. Logging to stderr until the file is available.")
		}
		l.retryAfter = now.Add(5 * time.Second)
	}
	if !l.headless {
		_, _ = l.stderr.Write(p)
	}
	return len(p), nil
}

func (l *desktopLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.file != nil {
		err := l.file.Close()
		l.file = nil
		if !errors.Is(err, os.ErrClosed) {
			return err
		}
	}
	return nil
}

package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenGOPNewViewersKeepRecoveryPicture(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires open-GOP fixture")
	}
	data, err := os.ReadFile(filepath.Join(dir, "open-gop.ts"))
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan []byte)
	ack := make(chan bool)
	m := NewTransport(3, time.Second, func(ctx context.Context, _ string, emit func([]byte)) error {
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case chunk := <-requests:
				emit(chunk)
				ack <- true
			}
		}
	})
	defer m.Close()
	subscribe := func() <-chan []byte {
		s, release, e := m.Subscribe("fixture", "")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(release)
		return s
	}
	recorder := subscribe()
	var live, cache <-chan []byte
	var full bytes.Buffer
	var framing transportFrames
	var anchorPTS uint64
	count, after := 0, 0
	for i := 0; i+tsPacket <= len(data); i += tsPacket {
		p := data[i : i+tsPacket]
		requests <- p
		<-ack
		framing.push(p, func(frame, tables, cold []byte) {
			if full.Len() == 0 {
				if len(tables) == 0 {
					return
				}
				full.Write(tables)
			}
			full.Write(frame)
		}, func() {})
		if p[1]&0x5f != 0x41 || p[2] != 0 {
			continue
		}
		if p[3]&0x20 != 0 && p[4] > 0 && p[5]&0x40 != 0 {
			count++
			if count == 2 {
				anchorPTS, _ = videoPTS(p)
			}
		} else if count == 2 {
			after++
			if after == 1 {
				live = subscribe()
			}
			if after == 8 {
				cache = subscribe()
			}
		}
	}
	if anchorPTS == 0 || live == nil || cache == nil {
		t.Fatal("missing open-GOP viewer joins")
	}
	read := func(s <-chan []byte) []byte {
		var b bytes.Buffer
		for len(s) > 0 {
			b.Write(<-s)
		}
		return b.Bytes()
	}
	established, later := read(recorder), read(live)
	if !bytes.Equal(established, full.Bytes()) {
		t.Fatal("new viewer changed the ongoing recorder")
	}
	if len(later) == 0 || !bytes.Equal(later, read(cache)) {
		t.Fatal("joining the live recovery picture and joining its replay produced different bytes")
	}
	probe := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "frame=pts", "-show_frames", "-of", "json", "pipe:0")
	probe.Stdin = bytes.NewReader(later)
	var diagnostics bytes.Buffer
	probe.Stderr = &diagnostics
	result, err := probe.Output()
	if err != nil || diagnostics.Len() != 0 {
		t.Fatalf("open-GOP cold decode: %v %s", err, &diagnostics)
	}
	var r struct {
		Frames []struct {
			PTS uint64 `json:"pts"`
		}
	}
	if err := json.Unmarshal(result, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Frames) < 50 || r.Frames[0].PTS != anchorPTS {
		t.Fatalf("expected new viewer to decode from the recovery point at %d", anchorPTS)
	}
	for i := 1; i < len(r.Frames); i++ {
		if r.Frames[i].PTS <= r.Frames[i-1].PTS {
			t.Fatalf("new viewer PTS regressed at frame %d", i)
		}
	}
}

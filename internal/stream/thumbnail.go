package stream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os/exec"
	"slices"
	"time"
)

const (
	maxThumbnailInput = 4 << 20
	maxThumbnailJPEG  = 128 << 10
	thumbnailPrefix   = 32 << 10
)

type thumbnailDecoder func(context.Context, []byte) ([]byte, error)

type thumbnailState struct {
	cancel         context.CancelFunc
	generation     uint64
	revision       uint64
	jpeg           []byte
	attempted      bool
	overviewUsed   bool
	retryOnFailure bool
	waitUntil      time.Time
	waiting        bool
	codec          string
	incoming       [8][sha256.Size]byte
	incomingCount  int
}

// EnableThumbnails uses the runtime FFmpeg to decode at most one short sample
// at a time. The manager never opens a second tuner or provider connection.
func (m *Manager) EnableThumbnails(binary string) {
	if binary == "" {
		return
	}
	nice, _ := exec.LookPath("nice")
	m.mu.Lock()
	defer m.mu.Unlock()
	m.decodeThumbnail = func(ctx context.Context, sample []byte) ([]byte, error) {
		return decodeJPEG(ctx, nice, binary, sample)
	}
}

// Thumbnail reads the current output image. An explicit overview request may
// retry one failed capture per output generation. Regular status polls and
// requests for already-cached images cannot schedule any decoder work.
func (m *Manager) Thumbnail(id string, requestCapture bool) (jpeg []byte, active bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.channels[id]
	if c == nil || len(c.subscribers) == 0 {
		return nil, false
	}
	t := &c.thumbnail
	if requestCapture && !t.overviewUsed && len(t.jpeg) == 0 {
		t.overviewUsed = true
		if t.attempted && t.cancel == nil {
			t.attempted = false
		} else {
			t.retryOnFailure = true
		}
	}
	return t.jpeg, true
}

// Call with m.mu held. Resetting cancels a decode and invalidates its result
// even if the decoder finishes before it observes cancellation.
func (m *Manager) resetThumbnail(c *channel) {
	if c.thumbnail.cancel != nil {
		c.thumbnail.cancel()
	}
	c.thumbnail = thumbnailState{generation: c.thumbnail.generation + 1}
}

type thumbnailContextKey struct{}

// PrepareThumbnailHandoff marks a change in source before it enters the mux.
// The returned observer sees the replacement input before each mux submission.
// With a reused process the mux can still deliver queued pictures from the old
// primary. Require the first matching coded picture before capturing output.
func PrepareThumbnailHandoff(ctx context.Context, codec string, newMux bool) func([]byte) bool {
	prepare, _ := ctx.Value(thumbnailContextKey{}).(func(string, bool) func([]byte) bool)
	if prepare == nil {
		return nil
	}
	return prepare(codec, newMux)
}

func (m *Manager) thumbnailHandoff(c *channel, codec string, newMux bool) func([]byte) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.decodeThumbnail == nil || m.channels[c.id] != c {
		return nil
	}
	m.resetThumbnail(c)
	c.thumbnail.waiting = !newMux
	c.thumbnail.waitUntil = time.Now().Add(8 * time.Second)
	c.thumbnail.codec = codec
	generation := c.thumbnail.generation
	if newMux {
		return nil
	}
	prefix := make([]byte, 0, thumbnailPrefix)
	frames := 0
	haveSignature := false
	return func(data []byte) bool {
		for len(data) >= tsPacket {
			p := data[:tsPacket]
			data = data[tsPacket:]
			if p[0] != 0x47 || p[1]&0x9f != 1 || p[2] != 0 {
				continue
			}
			payload := packetPayload(p)
			if p[1]&0x40 != 0 {
				frames++
				if frames > 12 {
					return true
				}
				prefix = prefix[:0]
				haveSignature = false
				if len(payload) < 9 || !bytes.HasPrefix(payload, []byte{0, 0, 1}) || 9+int(payload[8]) > len(payload) {
					continue
				}
				payload = payload[9+int(payload[8]):]
			}
			if frames == 0 || haveSignature {
				continue
			}
			prefix = append(prefix, payload[:min(len(payload), thumbnailPrefix-len(prefix))]...)
			if signature := pictureSignature(prefix, codec); signature != ([sha256.Size]byte{}) {
				m.mu.Lock()
				t := &c.thumbnail
				if t.generation != generation || !t.waiting || t.incomingCount == len(t.incoming) {
					m.mu.Unlock()
					return true
				}
				t.incoming[t.incomingCount] = signature
				t.incomingCount++
				m.mu.Unlock()
				haveSignature = true
			}
		}
		return false
	}
}

// The MPEG-TS mux can repacketise pictures and add headers while copying the
// slices unchanged. Fingerprint a slice prefix rather than transport bytes or
// timestamps. Only called while establishing a replacement's boundary.
func pictureSignature(data []byte, codec string) [sha256.Size]byte {
	for {
		i := bytes.Index(data, []byte{0, 0, 1})
		if i < 0 || len(data) < i+4 {
			return [sha256.Size]byte{}
		}
		data = data[i+3:]
		end := bytes.Index(data[1:], []byte{0, 0, 1})
		if end < 0 {
			end = len(data) - 1
		}
		unit := data[:end+1]
		isSlice := false
		switch codec {
		case "h264":
			typ := unit[0] & 31
			isSlice = typ == 1 || typ == 5
		case "hevc":
			isSlice = (unit[0]>>1)&63 <= 31
		case "mpeg2video", "mpeg1video":
			isSlice = unit[0] > 0 && unit[0] <= 0xaf
		}
		if isSlice && len(unit) >= 64 {
			return sha256.Sum256(unit[:64])
		}
		data = data[end+1:]
	}
}

func (m *Manager) offerThumbnail(c *channel, frame, tables []byte) {
	t := &c.thumbnail
	if m.decodeThumbnail == nil || m.closing || m.channels[c.id] != c || len(c.subscribers) == 0 || t.attempted {
		return
	}
	if t.waiting {
		if time.Now().After(t.waitUntil) || t.incomingCount == 0 {
			return
		}
		signature := pictureSignature(videoPrefix(frame), t.codec)
		if !slices.Contains(t.incoming[:t.incomingCount], signature) {
			return
		}
		t.waiting = false
	}
	if m.thumbnailBusy || len(tables) == 0 || len(tables)+len(frame) > maxThumbnailInput {
		return
	}
	// Tables are reused by the producer. The broadcast frame is already
	// immutable, so copy the larger sample off the playback lock.
	tables = bytes.Clone(tables)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.cancel, t.attempted = cancel, true
	m.thumbnailBusy = true
	generation, decode := t.generation, m.decodeThumbnail
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		jpeg, err := decode(ctx, append(tables, frame...))
		m.mu.Lock()
		defer m.mu.Unlock()
		m.thumbnailBusy = false
		if m.channels[c.id] != c || c.thumbnail.generation != generation {
			return
		}
		c.thumbnail.cancel = nil
		if ctx.Err() == context.Canceled {
			c.thumbnail.attempted = false
			return
		}
		if err == nil && len(jpeg) != 0 && len(jpeg) <= maxThumbnailJPEG && len(c.subscribers) != 0 {
			m.thumbnailRevision++
			c.thumbnail.jpeg, c.thumbnail.revision = jpeg, m.thumbnailRevision
		} else if c.thumbnail.retryOnFailure {
			c.thumbnail.attempted = false
		}
		c.thumbnail.retryOnFailure = false
	}()
}

func decodeJPEG(ctx context.Context, nice, binary string, sample []byte) ([]byte, error) {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-threads", "1",
		"-filter_threads", "1", "-max_alloc", "67108864", "-max_pixels", "12582912", "-probesize", "262144", "-analyzeduration", "500000",
		"-noautorotate", "-f", "mpegts", "-i", "pipe:0", "-map", "0:v:0", "-an", "-sn", "-dn",
		// Discard untrusted colour primaries before scaling the dashboard
		// preview. This filter never runs on the video sent to a viewer.
		"-frames:v", "1", "-vf", "setparams=color_primaries=unknown,scale=w='max(2,2*trunc(min(320,180*dar)/2))':h='max(2,2*trunc(min(180,320/dar)/2))',setsar=1",
		"-threads", "1", "-c:v", "mjpeg", "-q:v", "5", "-f", "image2pipe", "pipe:1"}
	if nice != "" {
		args = append([]string{"-n", "10", binary}, args...)
		binary = nice
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin = bytes.NewReader(sample)
	out := &thumbnailJPEG{}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	jpeg := out.Bytes()
	if len(jpeg) < 4 || !bytes.HasPrefix(jpeg, []byte{0xff, 0xd8}) || !bytes.HasSuffix(jpeg, []byte{0xff, 0xd9}) {
		return nil, errors.New("thumbnail decoder returned no complete JPEG")
	}
	return jpeg, nil
}

type thumbnailJPEG struct{ bytes.Buffer }

func (b *thumbnailJPEG) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxThumbnailJPEG {
		return 0, errors.New("thumbnail exceeded size limit")
	}
	return b.Buffer.Write(p)
}

package media

import (
	"hash/maphash"
	"math/bits"
	"slices"
)

const VideoLoop = "source video repeatedly looped"

const (
	loopHistory    = 2048
	ticksPerSecond = 90000
)

type pictureMark struct {
	hash, dts uint64
}

type replayRun struct {
	start                            uint64
	distinct                         [12]uint64
	period                           int64
	distance, count, largest, unique int
	sizes                            [bits.UintSize + 1]uint16
	suspect, confirmed               bool
}

// VideoLoops watches the normalised video PID. A fresh PES clock can conceal
// a replay of exactly the same coded pictures. Keep bounded, per-feed hashes
// only, never encoded video, and use decode order even for B pictures.
type VideoLoops struct {
	hash    maphash.Hash
	dts     uint64
	size    int
	active  bool
	cc      byte
	history []pictureMark
	last    map[uint64]int
	next    int
	run     replayRun
}

func (l *VideoLoops) Suspect() bool   { return l.run.suspect }
func (l *VideoLoops) Confirmed() bool { return l.run.confirmed }
func (l *VideoLoops) PeriodMS() int64 { return l.run.period / 90 }

func (l *VideoLoops) Push(data []byte) {
	for ; len(data) >= 188; data = data[188:] {
		p := data[:188]
		if p[1]&31 != 1 || p[2] != 0 {
			continue
		}
		if p[0] != 0x47 || p[1]&0x80 != 0 || p[3]&0xc0 != 0 {
			l.breakRun()
			continue
		}
		start := 4
		if p[3]&0x20 != 0 {
			start += 1 + int(p[4])
			if start > 188 || (p[4] > 0 && p[5]&0x80 != 0) {
				l.breakRun()
			}
		}
		if p[3]&0x10 == 0 {
			continue
		}
		if start >= 188 {
			l.breakRun()
			continue
		}
		if l.active && p[3]&15 != (l.cc+1)&15 {
			l.breakRun()
		}
		l.cc = p[3] & 15
		payload := p[start:]
		if p[1]&0x40 != 0 {
			if l.active && l.size > 0 {
				l.picture(l.hash.Sum64(), l.dts, l.size)
			}
			if pes, _ := clockFields(p); pes == 0 || payload[3]&0xf0 != 0xe0 || (payload[7]&0x40 != 0 && payload[8] < 10) || 9+int(payload[8]) > len(payload) {
				l.breakRun()
				continue
			}
			l.dts = decodeTimestamp(payload)
			payload = payload[9+int(payload[8]):]
			l.hash.Reset()
			l.active = true
			l.size = 0
		}
		if l.active {
			l.hash.Write(payload)
			l.size += len(payload)
		}
	}
}

func (l *VideoLoops) breakRun() {
	l.active = false
	l.run = replayRun{}
	if l.next > 0 {
		clear(l.last)
		l.next = 0
	}
}

// Require matching consecutive pictures at the same distance and media
// cadence. While following a run prefer its expected match over any newer
// occurrence of a common picture. A single replay only merits a closer look.
func (l *VideoLoops) picture(hash, dts uint64, size int) {
	if l.history == nil {
		l.history = make([]pictureMark, loopHistory)
		l.last = make(map[uint64]int, loopHistory)
	}
	idx := l.next % loopHistory
	prev, ok := l.last[hash]
	if l.run.distance > 0 {
		expected := l.next - l.run.distance
		if l.history[expected%loopHistory].hash == hash {
			prev, ok = expected, true
		}
	}
	old := l.history[idx].hash
	if l.next >= loopHistory && l.last[old] == l.next-loopHistory {
		delete(l.last, old)
	}
	l.history[idx] = pictureMark{hash, dts}
	l.last[hash] = l.next
	l.next++
	gap := l.next - 1 - prev
	if !ok || gap < 12 || gap >= loopHistory {
		l.run = replayRun{}
		return
	}
	period := clockDelta(dts, l.history[prev%loopHistory].dts)
	if period < ticksPerSecond*3/4 || period > 35*ticksPerSecond {
		l.run = replayRun{}
		return
	}
	r := &l.run
	step := clockDelta(dts, l.history[(l.next-2)%loopHistory].dts)
	if gap != r.distance || period-r.period > ticksPerSecond/10 || r.period-period > ticksPerSecond/10 || step <= 0 || step > ticksPerSecond/4 {
		*r = replayRun{distance: gap, start: dts, period: period}
	}
	r.count++
	// Static cards can contain large key pictures interleaved with tiny
	// skipped frames. Require substantial data in many different pictures.
	if size >= 512 && r.count <= gap {
		bucket := bits.Len(uint(size))
		r.sizes[bucket]++
		r.largest = max(r.largest, bucket)
		if r.unique < len(r.distinct) && !slices.Contains(r.distinct[:r.unique], hash) {
			r.distinct[r.unique] = hash
			r.unique++
		}
	}
	// For detailed frozen images, rate control can keep varying the
	// encoded bytes. Require at least 40% of the first matched cycle to
	// be substantial even relative to its largest picture. Each size
	// bucket covers a power of two. Very small pictures never qualify.
	substantial := 0
	for i := max(10, r.largest-4); i <= r.largest; i++ {
		substantial += int(r.sizes[i])
	}
	elapsed := clockDelta(dts, r.start)
	r.suspect = r.count >= 20 && r.unique == len(r.distinct) && 5*substantial >= 2*min(gap, r.count) && elapsed >= 2*ticksPerSecond
	r.confirmed = r.suspect && r.count >= gap+20 && elapsed >= r.period+2*ticksPerSecond
}

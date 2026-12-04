package media

import (
	"context"
	"testing"
	"time"
)

func outputClockPacket(audio bool, stamp uint64) []byte {
	packet := make([]byte, 188)
	packet[0], packet[1], packet[3] = 0x47, 0x41, 0x10
	if audio {
		packet[2] = 1
	}
	packet[6], packet[11], packet[12] = 1, 0x80, 5
	packet[13] = 0x20
	shiftFixturePES(packet[13:], stamp)
	return packet
}

func TestOutputPacerBoundsEitherTrackAndClockWrap(t *testing.T) {
	for _, fastAudio := range []bool{false, true} {
		var p outputPacer
		start := time.Now()
		now := start
		base := uint64(clockMask - 90000)
		for i := 0; i <= 300; i++ {
			arrived := start.Add(time.Duration(i) * 20 * time.Millisecond)
			if now.Before(arrived) {
				now = arrived
			}
			fast := base + uint64(i*3600)
			slow := base + uint64(i*1800)
			payload := append(outputClockPacket(fastAudio, fast), outputClockPacket(!fastAudio, slow)...)
			due, valid := p.deadline(payload, now)
			if !valid {
				t.Fatal("ordinary timestamp wrap rejected")
			}
			now = due
		}
		if elapsed := now.Sub(start); elapsed != 12*time.Second-outputBurst {
			t.Fatalf("fast audio %t: twelve media seconds delivered in %v", fastAudio, elapsed)
		}
	}
}

func TestOutputPacerIdleAndDiscontinuity(t *testing.T) {
	var p outputPacer
	start := time.Now()
	p.deadline(outputClockPacket(false, 90000), start)
	now := start.Add(time.Minute)
	// A gap matching elapsed wall time is legitimate. A pause must not
	// create a minute of credit to spend on a later fast feed.
	for _, step := range []int{25, 50} {
		p.deadline(outputClockPacket(false, uint64(90000+step*3600)), now)
	}
	due, ok := p.deadline(outputClockPacket(false, 90000+75*3600), now)
	if !ok || !due.After(now) {
		t.Fatal("idle channel accumulated unbounded burst credit")
	}
	if _, ok := p.deadline(outputClockPacket(false, 90000*3600), now); ok {
		t.Fatal("large forward clock jump accepted")
	}
	var reverse outputPacer
	reverse.deadline(outputClockPacket(true, 90000*10), start)
	if _, ok := reverse.deadline(outputClockPacket(true, 90000), start); ok {
		t.Fatal("large backwards clock jump accepted")
	}
}

func TestOutputPacerCancellation(t *testing.T) {
	var p outputPacer
	p.deadline(outputClockPacket(true, 0), time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.wait(ctx, outputClockPacket(true, 90000)); err != context.Canceled {
		t.Fatalf("cancelled output wait returned %v", err)
	}
}

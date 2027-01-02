// Package engine owns one primary/ghost pair per active channel. It neither
// synchronises programmes nor returns to a recovered former primary by preference.
package engine

import (
	"antennarr/internal/activity"
	"antennarr/internal/avc"
	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/media"
	"antennarr/internal/stream"
	"antennarr/internal/transfer"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Catalogue interface {
	Candidates(string, bool) ([]catalog.Candidate, error)
	Record(int64, catalog.Result) error
	Event(string, string, int64, string)
}
type CopyFunc func(context.Context, string, func([]byte)) error
type InspectFunc func(context.Context, []byte) (media.Info, error)
type Output interface {
	Send([]byte) bool
	Close()
	Stopped() bool
	LastOutput() time.Time
}
type Engine struct {
	metrics      sync.WaitGroup
	Meter        *PlaybackMeter
	Activity     *activity.Tracker
	NewOutput    func(context.Context, func([]byte), int) (Output, error)
	RaceSize     int
	Buffer       time.Duration
	StallTimeout time.Duration
	Catalogue    Catalogue
	Budget       *budget.Budget
	Copy         CopyFunc
	Inspect      InspectFunc
	Binary       string
	Preempt      func()
	mu           sync.Mutex
	live         map[string]Status
}
type Status struct {
	VideoReplays   int  `json:"video_replays"`
	DamagedWindows int  `json:"damaged_windows"`
	Looping        bool `json:"looping"`

	FirstOutputMS    int64  `json:"first_output_ms"`
	LastOutputAgeMS  int64  `json:"last_output_age_ms"` // -1 until the first shared output
	SwitchGapMS      int64  `json:"switch_gap_ms"`
	MeasuredSwitches int64  `json:"measured_switches"`
	PrimaryProcess   int    `json:"primary_process,omitempty"`
	GhostProcess     int    `json:"ghost_process,omitempty"`
	AudioCodec       string `json:"audio_codec"`
	SourceAudioCodec string `json:"source_audio_codec"`
	CodecSkips       int    `json:"codec_skips"`
	GhostCodec       string `json:"ghost_codec"`
	GhostAudioCodec  string `json:"ghost_audio_codec"`
	Recovery         string `json:"recovery"`
	LastIssue        string `json:"last_issue"`
	OutputRestarts   int    `json:"output_restarts"`
	RetrySeconds     int    `json:"retry_seconds"`
	SourceRetryMS    int64  `json:"source_retry_ms"` // next source check during recovery; zero if none
	PendingMetrics   int    `json:"pending_metrics"`
	DroppedMetrics   int    `json:"dropped_metrics"`
	Channel          string `json:"channel_id"`
	Primary          int64  `json:"primary"`
	Ghost            int64  `json:"ghost"`
	Candidates       int    `json:"candidate_connections"`
	Failovers        int    `json:"failovers"`
	PrimaryBytes     int64  `json:"primary_bytes"`
	Codec            string `json:"codec"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	Standby          string `json:"standby"`

	LastHandoff *HandoffTiming `json:"last_handoff,omitempty"`
}

func (e *Engine) Status() []Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []Status{}
	for _, v := range e.live {
		if v.LastHandoff != nil {
			latest := *v.LastHandoff
			v.LastHandoff = &latest
		}
		out = append(out, v)
	}
	return out
}
func (e *Engine) publish(v Status) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.live == nil {
		e.live = map[string]Status{}
	}
	e.live[v.Channel] = v
}

type chunk struct {
	at   time.Time
	data []byte
}
type feed struct {
	role           string
	traffic        *transfer.LiveRole
	process        atomic.Int64
	bufferDuration time.Duration
	stallTimeout   time.Duration
	candidate      catalog.Candidate
	cancel         context.CancelFunc
	started        time.Time
	analyzer       media.Analyzer
	info           media.Info
	ready          bool
	ring           []chunk
	ringBytes      int
	h264           h264Points
	stalls         []time.Time
	lastPacket     time.Time
	lastRecorded   time.Time

	ctx                   context.Context
	checkedReorders       int
	nextPresentationCheck time.Time
	videoDamage           videoDamageHistory
	loops                 media.VideoLoops
	lastReplayCheck       time.Time
	readyAt               time.Time
}
type event struct {
	f     *feed
	data  []byte
	ready bool
	info  media.Info
	err   error

	presentationFault bool
	damagedWindow     videoWindow
}

func (f *feed) buffer(b []byte) {
	if !f.ready || f.info.Codec == "h264" {
		f.h264.scan(b)
	}
	now := time.Now()
	f.ring = append(f.ring, chunk{now, b})
	f.ringBytes += len(b)
	for len(f.ring) > 1 && (now.Sub(f.ring[0].at) > f.bufferDuration || f.ringBytes > 4<<20) {
		f.ringBytes -= len(f.ring[0].data)
		f.ring[0] = chunk{}
		f.ring = f.ring[1:]
	}
}
func (f *feed) replay() [][]byte {
	// FFmpeg normalises video PID 256 and PMT PID 4096. Start on a signalled
	// random-access point and repeat tables so the next decoder can initialise.
	var pat, pmt []byte
	var position int64
	preferred, kind := f.h264Point()
	usePreferred := f.info.Codec == "h264" && kind != avc.None
	startChunk, startOffset := -1, 0
	for n, ch := range f.ring {
		for i := 0; i+188 <= len(ch.data); i += 188 {
			p := ch.data[i : i+188]
			pid := int(p[1]&31)<<8 | int(p[2])
			if pid == 0 {
				pat = append([]byte(nil), p...)
			}
			if pid == 4096 {
				pmt = append([]byte(nil), p...)
			}
			if (position == preferred || !usePreferred) && startChunk < 0 && pid == 256 && p[1]&0x40 != 0 && p[3]&0x20 != 0 && p[4] > 0 && p[5]&0x40 != 0 {
				startChunk = n
				startOffset = i
			}
			position += 188
		}
	}
	if startChunk < 0 {
		return nil
	}
	out := [][]byte{}
	if pat != nil {
		out = append(out, pat)
	}
	if pmt != nil {
		out = append(out, pmt)
	}
	out = append(out, f.ring[startChunk].data[startOffset:])
	for _, ch := range f.ring[startChunk+1:] {
		out = append(out, ch.data)
	}
	return out
}
func (f *feed) unhealthy(now time.Time) bool {
	s := f.analyzer.Snapshot()
	if s.ClockIssue != "" {
		return true
	}
	if !f.ready {
		return now.Sub(f.started) > 15*time.Second
	}
	return now.Sub(s.LastPacket) > f.stallTimeout || now.Sub(s.LastVideo) > f.stallTimeout+300*time.Millisecond || now.Sub(s.LastAudio) > f.stallTimeout+time.Second || len(f.stalls) >= 3 || s.InvalidAudio >= 3
}

// Run owns one channel controller. Feed selection and switching are serialised
// in its event loop; source goroutines communicate through a bounded queue.
// History and operational-event writes run separately so storage cannot stall
// live delivery. Cancellation closes the shared output and every upstream.
func (e *Engine) Run(parent context.Context, channel string, emit func([]byte)) error {
	started := time.Now()
	var firstOutput atomic.Int64
	var handoff handoffTrace
	logHandoff := func(v *HandoffTiming) {
		if v != nil {
			slog.Info("channel output after switch", "channel_id", stream.LogChannelID(channel), "gap_ms", v.OutputGapMS, "phases", v)
		}
	}
	deliverFromMux := func(muxID uint64, b []byte) {
		if len(b) == 0 {
			return
		}
		now := time.Now()
		first, completed := handoff.output(muxID, now)
		emit(b)
		if first {
			elapsed := now.Sub(started).Milliseconds()
			firstOutput.Store(elapsed)
			slog.Info("first channel output", "channel_id", stream.LogChannelID(channel), "startup_ms", elapsed)
		}
		logHandoff(completed)
	}
	// An admitted upstream needs provider capacity. Viewers joining an
	// existing channel share it without interrupting background checks.
	if e.Preempt != nil {
		e.Preempt()
	}
	if prepare, ok := e.Catalogue.(interface{ Prepare(context.Context, string) }); ok {
		prepare.Prepare(parent, channel)
	}
	candidates := e.Catalogue.Candidates

	initial, initialErr := candidates(channel, false)
	if initialErr != nil {
		return initialErr
	}
	if len(initial) == 0 {
		job := e.Activity.Begin("stream_recovery", "Channel has no eligible source accounts", 0, 0)
		job.Finish("failed")
		return errors.New("no eligible sources configured")
	}
	if e.Preempt != nil {
		e.Preempt()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	updates := newHistoryQueue()
	e.metrics.Add(1)
	go func() {
		defer e.metrics.Done()
		updates.run()
	}()
	// History writes finish independently: a database writer must not delay a retune.
	defer updates.close()
	droppedUpdates := 0
	var failedWrites atomic.Int64
	record := func(id int64, r catalog.Result) {
		if !r.Success {
			if observer, ok := e.Catalogue.(interface{ Invalidate(int64) }); ok {
				observer.Invalidate(id)
			}
		}
		updates.add(true, func() {
			write := func() error { return e.Catalogue.Record(id, r) }
			var err error
			if r.Success {
				err = write()
			} else {
				err = saveStrike(write)
			}
			if err != nil {
				failedWrites.Add(1)
				slog.Warn("stream health result could not be saved", "stream_id", id, "error_type", fmt.Sprintf("%T", err))
			}
		})
	}
	recordEvent := func(kind, channel string, id int64, reason string, accounts ...int64) {
		e.Meter.record(kind, reason)
		j := e.Activity.Begin("stream_recovery", reason, 0, id)
		outcome := "finished"
		if kind == "source_failure" {
			outcome = "failed"
		}
		if kind == "output_recovery" {
			outcome = "recovering"
		}
		if kind == "source_pool" {
			outcome = "waiting"
		}
		j.Finish(outcome)
		if !updates.add(false, func() {
			if writer, ok := e.Catalogue.(interface {
				PlaybackEvent(string, string, int64, int64, int64, string)
			}); ok && len(accounts) == 2 {
				writer.PlaybackEvent(kind, channel, id, accounts[0], accounts[1], reason)
				return
			}
			e.Catalogue.Event(kind, channel, id, reason)
		}) {
			droppedUpdates++
		}
	}
	events := make(chan event, 512)
	feeds := map[int64]*feed{}
	var wg sync.WaitGroup
	// A feed gets one attempt per acquisition pass. Exhaust the alternatives
	// before cycling the pool again; this is not a timed source cooldown.
	failedPass := map[int64]int64{}
	retries := retryHistory{}
	var primary, ghost *feed
	var video videoContinuity
	hadPrimary := false
	var mux Output
	var muxStarted, outputRetry time.Time
	var outputFailures, outputRestarts int
	var recovery, lastIssue string
	var recoveryJob *activity.Job
	defer func() {
		if recoveryJob != nil {
			recoveryJob.Finish("paused")
		}
	}()
	outputCodec := ""
	muxVersion := 0
	failovers := 0
	var videoReplays, damagedWindows int
	defer func() {
		cancel()
		for _, f := range feeds {
			f.traffic.Set(transfer.Other)
			f.cancel()
		}
		if mux != nil {
			mux.Close()
		}
		wg.Wait()
		e.mu.Lock()
		delete(e.live, channel)
		e.mu.Unlock()
	}()
	send := func(v event) {
		select {
		case events <- v:
		case <-ctx.Done():
		}
	}
	launch := func(c catalog.Candidate) bool {
		releaseClaim := func() {}
		if claims, ok := e.Catalogue.(interface{ ClaimPlayback(int64) (func(), bool) }); ok {
			var claimed bool
			releaseClaim, claimed = claims.ClaimPlayback(c.StreamID)
			if !claimed {
				return false
			}
		}
		release, ok := e.Budget.Reserve(c.AccountID, catalog.ProviderKey(c.Provider), c.Limit, true)
		if !ok {
			releaseClaim()
			return false
		}
		sourceCtx, stop := context.WithCancel(ctx)
		sourceCtx, traffic := transfer.WithLiveRole(sourceCtx)
		buffer := e.Buffer
		if buffer == 0 {
			buffer = 3 * time.Second
		}
		stall := e.StallTimeout
		if stall == 0 {
			stall = 1500 * time.Millisecond
		}
		// Keep the purpose of this attempt until it takes an active role.
		role := "startup candidate"
		if primary != nil {
			role = "standby candidate"
		} else if hadPrimary {
			role = "primary replacement candidate"
		}
		now := time.Now()
		f := &feed{
			ctx: sourceCtx, cancel: stop, role: role, traffic: traffic, candidate: c,
			bufferDuration: buffer, stallTimeout: stall, started: now, lastRecorded: now,
			nextPresentationCheck: now.Add(2 * time.Second),
		}
		feeds[c.StreamID] = f
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer release()
			defer releaseClaim()
			ready := false
			lastInspection := time.Time{}
			sample := make([]byte, 0, 256<<10)
			err := e.Copy(media.ObserveProcess(sourceCtx, func(pid int) { f.process.Store(int64(pid)) }), c.URL, func(b []byte) {
				if sourceCtx.Err() != nil {
					return
				}
				if f.analyzer.Push(b) != nil {
					stop()
					return
				}
				data := append([]byte(nil), b...)
				if !ready {
					const sampleLimit = 4 << 20
					sample = append(sample, b[:min(len(b), sampleLimit-len(sample))]...)
					stats := f.analyzer.Snapshot()
					if stats.VideoChanges >= 5 && stats.AudioChanges >= 5 && time.Since(lastInspection) >= 500*time.Millisecond {
						lastInspection = time.Now()
						info, err := e.Inspect(sourceCtx, sample)
						if err != nil {
							if errors.Is(err, media.ErrVideoPresentation) {
								f.analyzer.RejectPresentation()
								stop()
								return
							}
							// A full undecodable window cannot gain a later keyframe.
							if len(sample) == sampleLimit {
								sample = sample[:0]
							}
							send(event{f: f, data: data})
							return
						}
						ready = true
						send(event{f: f, ready: true, info: info})
					}
				}
				send(event{f: f, data: data})
			})
			slog.Debug("upstream finished", "channel_id", stream.LogChannelID(channel), "stream_id", c.StreamID, "account_id", c.AccountID, "cancelled", sourceCtx.Err() != nil, "error_type", fmt.Sprintf("%T", err), "duration_ms", time.Since(f.started).Milliseconds())
			if sourceCtx.Err() == nil {
				if err == nil {
					err = errors.New("source ended")
				}
				send(event{f: f, err: err})
			} else {
				send(event{f: f, err: errors.New("source cancelled")})
			}
		}()
		return true
	}
	const recruitInterval = 500 * time.Millisecond
	var lastRecruit time.Time
	recruitDelay := recruitInterval
	backoff := func() {
		recruitDelay = min(10*time.Second, max(recruitInterval, recruitDelay*2))
	}
	remove := func(f *feed, failed bool, reason string) {
		if f == nil {
			return
		}
		stalls := 1
		if reason == media.VideoDecodeDamage || reason == media.VideoLoop {
			stalls = 0
			lastIssue = reason
		}
		// A latched clock fault takes precedence over EOF, stall checks, or
		// release of an unused racer. Its media was still arriving.
		issue := f.analyzer.Snapshot().ClockIssue
		if issue != "" {
			failed = true
			stalls = 0
			reason = "source media clock drift"
			if issue == media.ClockVideoPresentation {
				reason = issue
			}
			lastIssue = issue
		}
		delete(feeds, f.candidate.StreamID)
		f.traffic.Set(transfer.Other)
		f.cancel()
		if primary == nil && f.role == "primary" {
			// The old primary is leaving before another source is available.
			handoff.start(time.Now(), f.analyzer.Snapshot(), "primary_unavailable")
			// When the primary disappears check previous mismatches again as a
			// last resort. Their format may have changed since the standby race.
			clear(video.rejected)
			// An optional standby search can be ten seconds between attempts.
			// Losing our only working feed warrants a check on the next tick
			// and another after 500 ms. Keep the failure ranking and limits.
			recruitDelay = 0
			if failed && issue == "" {
				lastIssue = reason
			}
		}
		if !failed {
			if reason == "" {
				reason = "released"
			}
			recordEvent("source_released", channel, f.candidate.StreamID, f.role+": "+reason+"; verified roster retained")
		}
		if failed {
			if f.ready {
				// Losing a working feed frees a slot even during pool backoff.
				lastRecruit = time.Time{}
			}
			recordEvent("source_failure", channel, f.candidate.StreamID, f.role+": "+reason)
			now := time.Now()
			failedPass[f.candidate.StreamID] = now.Unix()
			retries.failed(f.candidate.StreamID, now)
			record(f.candidate.StreamID, catalog.Result{Success: false, Reason: reason, Stalls: stalls, PlaybackSeconds: time.Since(f.lastRecorded).Seconds()})
		}
	}
	var clock media.SpliceClock
	var timeline media.MuxTimeline
	var pictures h264Boundary
	var preferIDRUntil time.Time
	switchPending := false
	var switchReason string
	var outgoingAccount int64
	var thumbnailInput func([]byte) bool
	sendOutput := func(f *feed, b []byte) bool {
		if f.info.Codec == "h264" {
			b = pictures.push(b)
		}
		b = clock.Rewrite(b)
		if len(b) == 0 {
			return true
		}
		switched := false
		if switchPending {
			for i := 0; i+188 <= len(b); i += 188 {
				p := b[i : i+188]
				if p[0] == 0x47 && p[1]&0x9f == 1 && p[2] == 0 && p[3]&0x10 != 0 {
					switched = true
					handoff.submitting(time.Now())
					break
				}
			}
		}
		if thumbnailInput != nil && thumbnailInput(b) {
			thumbnailInput = nil
		}
		accepted := mux.Send(b)
		if switched {
			logHandoff(handoff.submitted(accepted))
		}
		if !accepted {
			return false
		}
		if switched {
			switchPending = false
			failovers++
			recordEvent("failover", channel, f.candidate.StreamID, switchReason, f.candidate.AccountID, outgoingAccount)
		} else if outgoingAccount == 0 {
			recordEvent("playback_started", channel, f.candidate.StreamID, "Channel began playing", f.candidate.AccountID, 0)
		}
		outgoingAccount = f.candidate.AccountID
		return true
	}
	startMux := func(f *feed) error {
		if mux != nil && outputCodec != f.info.Codec+"/"+f.info.AudioCodec {
			if old, ok := mux.(interface{ Finish() }); ok {
				old.Finish()
			} else {
				mux.Close()
			}
			muxVersion = (muxVersion + 1) % 32
			mux = nil
		}
		if mux == nil {
			thumbnailInput = stream.PrepareThumbnailHandoff(parent, f.info.Codec, true)
			clock = media.SpliceClock{}
			var err error
			muxID := handoff.newMux()
			deliver := func(b []byte) { deliverFromMux(muxID, b) }
			if e.NewOutput != nil {
				mux, err = e.NewOutput(ctx, deliver, muxVersion)
			} else {
				mux, err = timeline.Remux(ctx, e.Binary, deliver, muxVersion)
			}
			muxStarted = time.Now()
			outputCodec = f.info.Codec + "/" + f.info.AudioCodec
			if err != nil {
				mux = nil
				return err
			}
		} else if switchPending {
			thumbnailInput = stream.PrepareThumbnailHandoff(parent, f.info.Codec, false)
			clock.Switch()
		}
		pictures = h264Boundary{needAccess: switchPending && f.info.Codec == "h264"}
		if _, kind := f.h264Point(); f.info.Codec == "h264" && kind == avc.Recovery {
			pictures.leading.Start()
		}
		for _, b := range f.replay() {
			if !sendOutput(f, b) {
				return errors.New("output backpressure")
			}
		}
		return nil
	}
	outputFailed := func(reason string) {
		if mux != nil {
			mux.Close()
			mux = nil
		}
		outputRestarts++
		muxVersion = (muxVersion + 1) % 32
		outputFailures++
		delay := 250 * time.Millisecond * time.Duration(1<<min(outputFailures-1, 5))
		outputRetry = time.Now().Add(delay)
		lastIssue = reason
		recovery = "Restarting channel output"
		if recoveryJob == nil {
			recoveryJob = e.Activity.Begin("output_recovery", recovery, 0, 0)
		}
		recoveryJob.Stage(reason + "; retrying output")
		recordEvent("output_recovery", channel, 0, reason)
	}
	// Poll the saved tuner preference at most once per second per playing channel.
	var height int
	var heightRead time.Time
	preferredHeight := func() int {
		if time.Since(heightRead) >= time.Second {
			if policy, ok := e.Catalogue.(interface{ PreferredHeight(string) int }); ok {
				height = policy.PreferredHeight(channel)
			}
			heightRead = time.Now()
		}
		return height
	}
	uhdAllowed := func() bool {
		if policy, ok := e.Catalogue.(interface{ UHDAllowed() bool }); ok {
			return policy.UHDAllowed()
		}
		return preferredHeight() == 2160
	}
	poolWaiting := false
	var nextLoopSearch time.Time
	recruit := func() {
		// A looping standby is still usable as a last resort if a feed
		// disappears entirely. Only retire it for a different candidate.
		replaceLoop := primary != nil && ghost != nil && ghost.loops.Confirmed() && !time.Now().Before(nextLoopSearch)
		if primary != nil && ghost != nil && primary.candidate.UHD == ghost.candidate.UHD && !replaceLoop {
			recruitDelay = recruitInterval
			return
		}
		pool, err := candidates(channel, true)
		if err != nil {
			backoff()
			return
		}
		race := e.RaceSize
		if policy, ok := e.Catalogue.(interface{ RaceSize(string) int }); ok {
			race = policy.RaceSize(channel)
		}
		if race == 0 {
			race = 5
		}
		var more []catalog.Candidate
		if compatible, ok := e.Catalogue.(interface {
			CandidatesForCodec(string, string) ([]catalog.Candidate, error)
		}); ok && video.codec != "" {
			more, _ = compatible.CandidatesForCodec(channel, video.codec)
		} else {
			more, _ = candidates(channel, false)
		}
		seen := map[int64]bool{}
		for _, c := range pool {
			seen[c.StreamID] = true
		}
		for _, c := range more {
			if !seen[c.StreamID] {
				pool = append(pool, c)
				seen[c.StreamID] = true
			}
		}
		// Only remember failures still in this bounded candidate pool.
		for id := range failedPass {
			if !seen[id] {
				delete(failedPass, id)
			}
		}
		diversity := false
		if policy, ok := e.Catalogue.(interface{ PreferDiversity(string) bool }); ok {
			diversity = policy.PreferDiversity(channel)
		}
		pool = catalog.OrderCandidates(pool, false, diversity)
		levels := retries.order(pool, primary, diversity, time.Now())
		allowUHD := uhdAllowed()
		preferredUHD := allowUHD
		if primary != nil {
			preferredUHD = primary.candidate.UHD
		}
		targetHeight := preferredHeight()
		used := map[int64]bool{}
		starting := false
		best := maxRetryLevel
		pendingPreferred := false
		pendingHeight := false
		for _, f := range feeds {
			used[f.candidate.AccountID] = true
			if !f.ready {
				starting = true
				// Protect a better standby attempt while it decodes. With no
				// primary, let retries join a slow race at the next check.
				if primary != nil {
					best = min(best, levels[f.candidate.StreamID])
				}
			}
			if f != primary && f != ghost && f.candidate.UHD == preferredUHD {
				pendingPreferred = true
				if f.candidate.Height == targetHeight {
					pendingHeight = true
				}
			}
		}
		var preferred, fallback, otherCodec []catalog.Candidate
		now := time.Now()
		for _, c := range pool {
			if c.UHD && !allowUHD {
				continue
			}
			if failedAt, failed := failedPass[c.StreamID]; failed && c.LastSuccess <= failedAt {
				continue
			}
			if feeds[c.StreamID] != nil || used[c.AccountID] || video.held(c, now) {
				continue
			}
			if video.different(c) {
				otherCodec = append(otherCodec, c)
			} else if c.UHD == preferredUHD {
				preferred = append(preferred, c)
			} else {
				fallback = append(fallback, c)
			}
		}
		if replaceLoop {
			nextLoopSearch = now.Add(10 * time.Second)
			if len(preferred) > 0 || len(fallback) > 0 {
				old := ghost
				ghost = nil
				remove(old, true, media.VideoLoop)
				nextLoopSearch = now.Add(time.Minute)
			}
		}
		// Race the best available group together. Only a successful launch
		// narrows the group, so a busy account cannot block a last resort.
		launched := 0
		launchTier := func(tier []catalog.Candidate) {
			for _, c := range tier {
				if len(feeds) >= race || levels[c.StreamID] > best {
					break
				}
				if used[c.AccountID] {
					continue
				}
				if launch(c) {
					best = levels[c.StreamID]
					launched++
					used[c.AccountID] = true
				}
			}
		}
		// Race verified streams at the requested height first. A ready ghost
		// is always promoted immediately, irrespective of resolution.
		exact, other := resolutionTiers(preferred, targetHeight)
		launchTier(exact)
		if launched == 0 && !pendingHeight {
			launchTier(other)
		}
		// Do not race HD against still-starting UHD (or change an established HD
		// session to UHD). Cross-class feeds are the last available fallback.
		if launched == 0 && !pendingPreferred && ghost == nil {
			launchTier(fallback)
		}

		// A stale codec tag is never a ban, but do not spend a race slot on
		// it while a compatible or unclassified feed is still starting.
		if launched == 0 && !starting && ghost == nil {
			launchTier(otherCodec)
		}
		if launched > 0 || starting {
			recruitDelay = recruitInterval
			poolWaiting = false
		} else {
			// Untried streams may all be at capacity. Start a new pass on
			// the next retry without losing the session's failure ranking.
			clear(failedPass)
			backoff()
			if !poolWaiting && ghost == nil {
				recordEvent("source_pool", channel, 0, "No additional eligible source slots; retrying automatically")
				poolWaiting = true
			}
		}
	}
	promote := func(f *feed) error {
		old := primary
		if old != nil && preferIDRUntil.IsZero() {
			// With a ready standby the selection itself is the decision. A
			// subsequent choice of a better entry picture retains that decision.
			handoff.start(time.Now(), old.analyzer.Snapshot(), "replacement_selected")
		}
		primary = f
		f.role = "primary"
		f.traffic.Set(transfer.LivePrimary)
		if ghost == f {
			ghost = nil
		}
		if old != nil {
			old.traffic.Set(transfer.Other)
		}
		preferIDRUntil = time.Time{}
		if hadPrimary {
			handoff.promote(time.Now())
			switchPending = true
			switchReason = "replacement source ready"
			if old != nil {
				switchReason = "promoted live ghost"
			}
			// A recovery-point I picture can leave pictures from the old encoder
			// queued in a running H.264 decoder. Briefly prefer a genuine IDR.
			if _, kind := f.h264Point(); f.info.Codec == "h264" && strings.HasPrefix(outputCodec, "h264/") && kind != avc.IDR {
				preferIDRUntil = time.Now().Add(2 * time.Second)
				recovery = "Waiting for an H.264 IDR picture"
				return nil
			}
		}
		hadPrimary = true
		return startMux(f)
	}
	failSource := func(f *feed, now time.Time, reason string) {
		if ghost == f {
			ghost = nil
		}
		if primary == f {
			if ghost != nil && !ghost.unhealthy(now) {
				if err := promote(ghost); err != nil {
					outputFailed("Could not start replacement output")
				}
			} else {
				primary = nil
			}
		}
		remove(f, true, reason)
	}
	recruit()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	lastRecruit = time.Now()
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-events:
			f := ev.f
			if feeds[f.candidate.StreamID] != f {
				continue
			}
			if ev.damagedWindow.end != 0 {
				now := time.Now()
				// Keep a recoverable source when there is no working alternate.
				if f == primary {
					damagedWindows++
					confirmed := f.videoDamage.confirm(ev.damagedWindow, now)
					slog.Info("video damage detected", "channel_id", stream.LogChannelID(channel), "stream_id", f.candidate.StreamID, "confirmed", confirmed)
					if confirmed {
						// Allow an otherwise healthy replacement time to reach
						// its next random access point without a fresh scan.
						f.videoDamage.pendingUntil = now.Add(8 * time.Second)
					}
				}
				continue
			}
			if ev.presentationFault {
				f.analyzer.RejectPresentation()
			}
			// The analyser runs ahead of the event queue. Check its latched clock
			// verdict before announcing readiness or forwarding another packet.
			if ev.err != nil || f.analyzer.Snapshot().ClockIssue != "" {
				failSource(f, time.Now(), "source stopped")
				continue
			}
			if ev.ready {
				f.ready = true
				f.readyAt = time.Now()
				f.info = ev.info
				f.analyzer.SetAudioCodec(ev.info.AudioCodec)
				record(f.candidate.StreamID, catalog.Result{Success: true, StartupMS: time.Since(f.started).Milliseconds(), Reason: "startup media decoded", Codec: f.info.Codec, Width: f.info.Width, Height: f.info.Height})
				if !video.accept(f.candidate.StreamID, f.info.Codec, primary != nil, time.Now()) {
					slog.Info("playback source skipped", "channel_id", stream.LogChannelID(channel), "stream_id", f.candidate.StreamID, "reason", "video_codec_mismatch", "expected_codec", loggedCodec(video.codec), "observed_codec", loggedCodec(f.info.Codec))
					remove(f, false, "video codec mismatch")
					lastRecruit = time.Time{}
					continue
				}
				if primary == nil {
					if err := promote(f); err != nil {
						outputFailed("Could not start channel output")
					}
				} else if ghost == nil && f != primary {
					ghost = f
					f.role = "standby"
					f.traffic.Set(transfer.LiveStandby)
				} else if ghost != nil && f != primary && ghost.candidate.UHD != primary.candidate.UHD && f.candidate.UHD == primary.candidate.UHD {
					old := ghost
					ghost = f
					f.role = "standby"
					f.traffic.Set(transfer.LiveStandby)
					remove(old, false, "")
				}
				if primary != nil && ghost != nil {
					for _, other := range feeds {
						if other != primary && other != ghost && (primary.candidate.UHD == ghost.candidate.UHD || other.candidate.UHD != primary.candidate.UHD) {
							remove(other, false, "")
						}
					}
				}
			}
			if ev.data != nil {
				now := time.Now()
				if f.ready && !f.lastPacket.IsZero() && now.Sub(f.lastPacket) > 350*time.Millisecond {
					f.stalls = append(f.stalls, now)
				}
				f.lastPacket = now
				for len(f.stalls) > 0 && now.Sub(f.stalls[0]) > 10*time.Second {
					f.stalls = f.stalls[1:]
				}
				f.buffer(ev.data)
				if f.ready && f.info.Codec == "h264" {
					suspect, confirmed := f.loops.Suspect(), f.loops.Confirmed()
					f.loops.Push(ev.data)
					if f == primary {
						if !suspect && f.loops.Suspect() {
							videoReplays++
							// A single replay is not damage. Bring the next bounded
							// decode check forward to look for a broken splice.
							if now.Sub(f.lastReplayCheck) >= 10*time.Second {
								f.lastReplayCheck = now
								f.videoDamage.next = now
								slog.Info("repeated video observed", "channel_id", stream.LogChannelID(channel), "stream_id", f.candidate.StreamID, "period_ms", f.loops.PeriodMS())
							}
						}
						if f.loops.Confirmed() {
							if videoAlternate(ghost, now) && now.Sub(ghost.readyAt) >= time.Duration(f.loops.PeriodMS())*time.Millisecond+2500*time.Millisecond {
								failSource(f, now, media.VideoLoop)
								continue
							}
							if !confirmed {
								slog.Warn("video loop without a healthy standby", "channel_id", stream.LogChannelID(channel), "stream_id", f.candidate.StreamID, "period_ms", f.loops.PeriodMS())
							}
						}
					}
				}
				e.checkVideo(f, now, &wg, events, f == primary && ghost != nil)
				if primary == f && mux != nil && preferIDRUntil.IsZero() {
					if !sendOutput(f, ev.data) {
						outputFailed("Output queue or process stopped")
					}
				}
			}
		case now := <-tick.C:
			if primary != nil && !preferIDRUntil.IsZero() && !primary.unhealthy(now) {
				_, kind := primary.h264Point()
				// Keep a viable open-GOP feed as standby if a new candidate has
				// a closed decoder entry point before the preference expires.
				if kind != avc.IDR && ghost != nil && !ghost.unhealthy(now) {
					if _, other := ghost.h264Point(); ghost.info.Codec == "h264" && other == avc.IDR {
						old := primary
						if err := promote(ghost); err != nil {
							outputFailed("Could not start replacement output")
						}
						ghost, old.role = old, "standby"
						old.traffic.Set(transfer.LiveStandby)
					}
				}
				if !preferIDRUntil.IsZero() && (kind == avc.IDR || !now.Before(preferIDRUntil)) {
					preferIDRUntil = time.Time{}
					if kind != avc.IDR {
						lastIssue = "H.264 replacement has no buffered IDR; continuing at the next available random-access picture"
						recordEvent("output_recovery", channel, primary.candidate.StreamID, lastIssue)
					}
					if err := startMux(primary); err != nil {
						outputFailed("Could not start replacement output")
					}
				}
			}
			if !uhdAllowed() {
				for _, f := range feeds {
					if f.candidate.UHD {
						if primary == f {
							primary = nil
						}
						if ghost == f {
							ghost = nil
						}
						remove(f, false, "")
						recordEvent("source_policy", channel, f.candidate.StreamID, "UHD disabled; selecting a non-UHD source")
					}
				}
				if primary == nil && ghost != nil && !ghost.unhealthy(now) {
					if err := promote(ghost); err != nil {
						outputFailed("Could not start non-UHD replacement")
					}
				}
			}
			// A corrupt elementary audio stream can retain progressing source PTS.
			// Verify audio after decoding as well, while distinguishing a stopped
			// output process (handled above) from a source losing only its audio.
			audioStalled := false
			if health, ok := mux.(interface{ OutputStats() media.Stats }); ok && primary != nil {
				st := health.OutputStats()
				audioStalled = !mux.Stopped() && now.Sub(muxStarted) > 5*time.Second && !st.LastVideo.IsZero() && now.Sub(st.LastVideo) < time.Second && (st.LastAudio.IsZero() || now.Sub(st.LastAudio) > 3*time.Second)
				if decoder, ok := mux.(interface{ AudioDecodeFailed() bool }); ok && decoder.AudioDecodeFailed() && (mux.Stopped() || now.Sub(muxStarted) > 2*time.Second) && (st.LastAudio.IsZero() || now.Sub(st.LastAudio) > time.Second) {
					audioStalled = true
				}
			}
			if primary != nil && preferIDRUntil.IsZero() && !primary.unhealthy(now) && !audioStalled {
				if mux != nil {
					at := mux.LastOutput()
					if at.IsZero() {
						at = muxStarted
					}
					if mux.Stopped() {
						outputFailed("Output process stopped")
					} else if pictures.needAccess {
						if pictures.expired(now) {
							failSource(primary, now, "no complete H.264 entry picture")
							continue
						}
					} else if now.Sub(at) > 5*time.Second {
						outputFailed("Output stopped delivering media")
					}
				}
				if mux == nil && !now.Before(outputRetry) {
					if err := startMux(primary); err != nil {
						outputFailed("Output restart failed; keeping healthy feeds")
					}
				}
				if mux != nil && !mux.LastOutput().IsZero() {
					recovery = ""
					if recoveryJob != nil {
						recoveryJob.Finish("finished")
						recoveryJob = nil
					}
					if now.Sub(muxStarted) > 30*time.Second {
						outputFailures = 0
					}
				}
			}
			if primary != nil && now.Before(primary.videoDamage.pendingUntil) && videoAlternate(ghost, now) {
				failSource(primary, now, media.VideoDecodeDamage)
				continue
			}
			if primary != nil && (primary.unhealthy(now) || audioStalled) {
				reason := "video, audio, or transport stalled"
				if audioStalled {
					reason = "source audio could not be decoded"
				}
				failSource(primary, now, reason)
			}
			if ghost != nil && ghost.unhealthy(now) {
				failSource(ghost, now, "standby stalled")
			}
			for _, f := range feeds {
				if !f.ready && f.unhealthy(now) {
					remove(f, true, "source startup timeout")
				}
			}
			if primary != nil {
				if primary.loops.Confirmed() || now.Before(primary.videoDamage.pendingUntil) {
					primary.lastRecorded = now
				} else if now.Sub(primary.lastRecorded) >= 30*time.Second {
					record(primary.candidate.StreamID, catalog.Result{Success: true, Reason: "stable playback", PlaybackSeconds: now.Sub(primary.lastRecorded).Seconds(), Codec: primary.info.Codec, Width: primary.info.Width, Height: primary.info.Height})
					primary.lastRecorded = now
				}
			}
			// A confirmed incompatible replacement must never be stitched into
			// this response. Allow a bounded search and finish pending probes
			// before asking the player to open a fresh stream.
			if !video.retryUntil.IsZero() && !now.Before(video.retryUntil) {
				if len(feeds) == 0 {
					recordEvent("source_policy", channel, 0, "Video codec change requires a new tune")
					return stream.ErrCodecChange
				}
			} else if now.Sub(lastRecruit) >= recruitDelay {
				recruit()
				lastRecruit = now
				if hadPrimary && primary == nil {
					handoff.sourceCheck()
					slog.Debug("channel source check", "channel_id", stream.LogChannelID(channel), "candidates", len(feeds), "interval_ms", recruitDelay.Milliseconds())
				}
			}
			// A catalogue read may have taken part of the retry interval.
			// Sample current ages here, not at the scheduled tick time.
			now = time.Now()
			retrySeconds := 0
			if now.Before(outputRetry) {
				retrySeconds = int(outputRetry.Sub(now).Seconds()) + 1
			}
			lastHandoff, measuredSwitches, lastOutput := handoff.snapshot()
			status := Status{FirstOutputMS: firstOutput.Load(), LastHandoff: lastHandoff, MeasuredSwitches: measuredSwitches, Recovery: recovery, LastIssue: lastIssue, OutputRestarts: outputRestarts, RetrySeconds: retrySeconds, PendingMetrics: updates.size(), DroppedMetrics: droppedUpdates + int(failedWrites.Load()), Channel: channel, Candidates: len(feeds), Failovers: failovers, Standby: "recruiting"}
			status.LastOutputAgeMS = elapsedMS(lastOutput, now)
			// Report an interruption on the first tick, without treating a
			// normal initial tune as a recovery or masking a later mux retry.
			if primary == nil && (hadPrimary || now.Sub(started) > 30*time.Second) {
				status.Recovery = "Waiting for a working source"
				if !video.retryUntil.IsZero() {
					status.Recovery = "Waiting for a compatible video source"
				}
				next := lastRecruit.Add(recruitDelay)
				if video.retryUntil.IsZero() || (next.Before(video.retryUntil) && now.Before(video.retryUntil)) {
					status.SourceRetryMS = max(1, next.Sub(now).Milliseconds())
				}
			}
			status.CodecSkips = video.skips
			status.VideoReplays, status.DamagedWindows = videoReplays, damagedWindows
			if lastHandoff != nil {
				status.SwitchGapMS = lastHandoff.OutputGapMS
			}
			if primary != nil {
				status.Looping = primary.loops.Confirmed()
				status.Primary = primary.candidate.AccountID
				status.PrimaryProcess = int(primary.process.Load())
				status.PrimaryBytes = primary.analyzer.Snapshot().Bytes
				status.Codec = primary.info.Codec
				status.AudioCodec = "aac"
				status.SourceAudioCodec = primary.info.AudioCodec
				status.Width = primary.info.Width
				status.Height = primary.info.Height
			}
			if poolWaiting && ghost == nil {
				status.Standby = "waiting for eligible source slots"
			}
			if ghost != nil {
				status.Ghost = ghost.candidate.AccountID
				status.GhostProcess = int(ghost.process.Load())
				status.GhostCodec = ghost.info.Codec
				status.GhostAudioCodec = ghost.info.AudioCodec
				status.Standby = "receiving"
			}
			e.publish(status)
		}
	}
}

// FlushMetrics is called after all channel controllers stop during shutdown.
func (e *Engine) FlushMetrics(ctx context.Context) error {
	done := make(chan struct{})
	go func() { e.metrics.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func resolutionTiers(pool []catalog.Candidate, height int) (exact, other []catalog.Candidate) {
	if height == 0 {
		return pool, nil
	}
	for _, c := range pool {
		if c.Height == height {
			exact = append(exact, c)
		} else {
			other = append(other, c)
		}
	}
	return
}

package logos

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/ingest"
	"antennarr/internal/moderation"
	"antennarr/internal/netguard"
)

// Service downloads selected channel artwork serially. Only the background
// worker contacts providers. Playlist reads and image requests are local.
type Service struct {
	Store           *catalog.Store
	GuideCandidates func(context.Context) (map[string]string, error)
	Client          *http.Client
	Budget          *budget.Budget
	Settings        func() config.Settings
	Live            func() bool

	mu          sync.Mutex
	epoch       uint64
	cancel      context.CancelFunc
	done        chan struct{}
	diagnostics map[string]Diagnostic
	retry       map[[32]byte]retryWindow
	hostRetry   map[string]time.Time
}

func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if !s.Settings().ScansPaused && s.Budget.Snapshot().Live == 0 && (s.Live == nil || !s.Live()) {
			s.refresh(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Preempt gives the provider slot back before playback selects an upstream.
func (s *Service) Preempt() {
	s.mu.Lock()
	s.epoch++
	done := s.done
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *Service) generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

func (s *Service) refresh(ctx context.Context) {
	// A tune or a settings change invalidates the entire selection, including
	// requests waiting for the global gap between hosts.
	epoch := s.generation()
	streams, err := s.Store.StreamLogoOptions(ctx)
	if err != nil {
		return
	}
	guides, err := s.GuideCandidates(ctx)
	if err != nil {
		return
	}
	current, err := s.Store.ChannelLogos(ctx, "")
	if err != nil {
		return
	}

	// Prefer a matched guide station. A broken icon falls back to a mapped
	// stream on the next pass. A healthy cached image survives failed refreshes.
	now := time.Now()
	if s.retry == nil {
		s.retry = make(map[[32]byte]retryWindow)
	}
	for key, retry := range s.retry {
		if !now.Before(retry.until) {
			delete(s.retry, key)
		}
	}
	for host, until := range s.hostRetry {
		if !now.Before(until) {
			delete(s.hostRetry, host)
		}
	}
	pending := make(map[string][]catalog.LogoTarget)
	for id, raw := range guides {
		streams[id] = guideFirst(raw, streams[id])
	}
	diagnostics := make(map[string]Diagnostic, len(streams))
	for id, choices := range streams {
		if current[id].Custom {
			continue
		}
		raw, state := s.choose(now, choices, guides[id], current[id])
		diagnostics[id] = state
		if raw != "" {
			pending[raw] = append(pending[raw], catalog.LogoTarget{ID: id, Guide: raw == guides[id]})
		}
	}
	s.mu.Lock()
	if epoch != s.epoch {
		s.mu.Unlock()
		return
	}
	s.diagnostics = diagnostics
	s.mu.Unlock()

	// One request per host per pass. Rotating the map order avoids starving
	// another provider, and one image can supply several tuners.
	tried := make(map[string]bool)
	var next time.Time
	for raw, channels := range pending {
		if ctx.Err() != nil || s.Budget.Snapshot().Live > 0 {
			return
		}
		host := catalog.ProviderKey(raw)
		if tried[host] {
			continue
		}
		tried[host] = true
		// Allow other hosts their turn without repeatedly reserving a
		// still-busy global slot. Rebuild the plan after at most a minute.
		if next.After(now.Add(time.Minute)) || time.Since(now) >= time.Minute {
			return
		}
		if wait := time.Until(next); wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		data, err := s.downloadSelected(ctx, raw, epoch, channels)
		if errors.Is(err, context.Canceled) {
			return
		}
		if errors.Is(err, errDeferred) {
			continue
		}
		if epoch != s.generation() {
			return
		}
		next = time.Now().Add(time.Duration(s.Settings().CheckGlobalSeconds) * time.Second)
		if err != nil {
			issue := issueFor(err)
			s.retry[sha256.Sum256([]byte(raw))] = retryWindow{time.Now().Add(6 * time.Hour), issue}
			for _, ch := range channels {
				_, state := s.choose(time.Now(), streams[ch.ID], guides[ch.ID], current[ch.ID])
				if state.State == "queued" {
					state.Issue = issue
				}
				s.mu.Lock()
				diagnostics[ch.ID] = state
				s.mu.Unlock()
			}
			continue
		}
		for _, ch := range channels {
			if err := s.Store.CacheLogo(ctx, ch.ID, raw, ch.Guide, data, time.Now().Add(7*24*time.Hour)); err != nil {
				return
			}
			s.mu.Lock()
			diagnostics[ch.ID] = Diagnostic{State: "ready", Choices: len(streams[ch.ID])}
			s.mu.Unlock()
		}
	}
}

var errDeferred = errors.New("logo download deferred")

func (s *Service) downloadSelected(ctx context.Context, raw string, epoch uint64, targets []catalog.LogoTarget) ([]byte, error) {
	if ingest.LogoURL(raw) == "" {
		return nil, errInvalid
	}
	host := catalog.ProviderKey(raw)
	settings := s.Settings()
	if settings.ScansPaused || time.Now().Before(s.hostRetry[host]) || !s.Budget.CanReserveLogo(host) {
		return nil, errDeferred
	}
	// A viewer may still be waiting for discovery, with no upstream yet.
	if epoch != s.generation() || ctx.Err() != nil || (s.Live != nil && s.Live()) {
		return nil, context.Canceled
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var release func()
	globalGap := time.Duration(settings.CheckGlobalSeconds) * time.Second
	hostGap := time.Duration(settings.CheckAPISeconds) * time.Second
	granted, err := s.Store.ReserveLogoCheck(ctx, raw, targets, globalGap, hostGap, func() error {
		// A pause or tune can pre-empt a pending check before it has a
		// cancellation handle. Roll back both pacing deadlines in that case.
		s.mu.Lock()
		defer s.mu.Unlock()
		if epoch != s.epoch || ctx.Err() != nil || (s.Live != nil && s.Live()) {
			return context.Canceled
		}
		var ok bool
		release, ok = s.Budget.ReserveLogo(host)
		if !ok {
			return errDeferred
		}
		s.cancel, s.done = cancel, make(chan struct{})
		return nil
	})
	if release != nil {
		defer func() {
			release()
			s.mu.Lock()
			close(s.done)
			s.cancel, s.done = nil, nil
			s.mu.Unlock()
		}()
	}
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return nil, context.Canceled
	}
	if err != nil || !granted {
		return nil, errDeferred
	}

	client := *s.Client
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		r.Header.Del("Referer")
		if len(via) >= 3 || r.URL.User != nil || catalog.ProviderKey(r.URL.Host) != host {
			return http.ErrUseLastResponse
		}
		return netguard.URL(r.URL)
	}
	response, err := netguard.Request(ctx, &client, http.MethodGet, raw)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, context.Canceled
		}
		return nil, errNetwork
	}
	defer response.Body.Close()
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, context.Canceled
	}
	if response.StatusCode == http.StatusTooManyRequests {
		// Limit artwork from this host without penalising subscriber accounts.
		now := time.Now()
		if until := moderation.RetryAfter(response.Header.Get("Retry-After"), now); until.After(now) {
			if s.hostRetry == nil {
				s.hostRetry = make(map[string]time.Time)
			}
			s.hostRetry[host] = until
		}
	}
	if response.StatusCode != http.StatusOK {
		return nil, httpFailure(response.StatusCode)
	}
	if response.ContentLength > MaxBytes {
		return nil, ErrTooLarge
	}
	data, err := Normalise(response.Body)
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, context.Canceled
	}
	return data, err
}

// Keep the guide at the front without counting the same signed URL twice.
// The worker owns the options slice returned by the catalogue.
func guideFirst(guide string, options []string) []string {
	if guide == "" {
		return options
	}
	if i := slices.Index(options, guide); i >= 0 {
		copy(options[1:i+1], options[:i])
		options[0] = guide
		return options
	}
	return append([]string{guide}, options...)
}

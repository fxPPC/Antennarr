package logos

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"sync"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/ingest"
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

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	retry  map[[32]byte]time.Time
}

func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if !s.Settings().ScansPaused && s.Budget.Snapshot().Live == 0 {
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
	done := s.done
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

type selection struct {
	id    string
	guide bool
}

func (s *Service) refresh(ctx context.Context) {
	streams, err := s.Store.StreamLogoCandidates(ctx)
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
		s.retry = make(map[[32]byte]time.Time)
	}
	for key, until := range s.retry {
		if !now.Before(until) {
			delete(s.retry, key)
		}
	}
	pending := make(map[string][]selection)
	for id, raw := range guides {
		if !now.Before(s.retry[sha256.Sum256([]byte(raw))]) {
			streams[id] = raw
		}
	}
	for id, raw := range streams {
		guide := raw == guides[id]
		if raw == "" || current[id].Fresh(raw, guide, now) || now.Before(s.retry[sha256.Sum256([]byte(raw))]) {
			continue
		}
		pending[raw] = append(pending[raw], selection{id, guide})
	}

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
		data, err := s.download(ctx, raw)
		if errors.Is(err, context.Canceled) {
			return
		}
		if errors.Is(err, errDeferred) {
			continue
		}
		next = time.Now().Add(time.Duration(s.Settings().CheckGlobalSeconds) * time.Second)
		if err != nil {
			s.retry[sha256.Sum256([]byte(raw))] = time.Now().Add(6 * time.Hour)
			continue
		}
		for _, ch := range channels {
			if err := s.Store.CacheLogo(ctx, ch.id, raw, ch.guide, data, time.Now().Add(7*24*time.Hour)); err != nil {
				return
			}
		}
	}
}

var errDeferred = errors.New("logo download deferred")

func (s *Service) download(ctx context.Context, raw string) ([]byte, error) {
	if ingest.LogoURL(raw) == "" {
		return nil, errInvalid
	}
	host := catalog.ProviderKey(raw)
	settings := s.Settings()
	if settings.ScansPaused || !s.Budget.CanReserveLogo(host) {
		return nil, errDeferred
	}
	// Share catalogue pacing without marking a subscriber account unhealthy
	// when its optional artwork is missing. Never wait in a provider slot.
	ready, err := s.Store.ReserveCheck(host, "api", 0, time.Duration(settings.CheckGlobalSeconds)*time.Second, time.Duration(settings.CheckAPISeconds)*time.Second)
	if err != nil || ready != 0 {
		return nil, errDeferred
	}
	s.mu.Lock()
	if ctx.Err() != nil || (s.Live != nil && s.Live()) {
		s.mu.Unlock()
		return nil, context.Canceled
	}
	release, ok := s.Budget.ReserveLogo(host)
	if !ok {
		s.mu.Unlock()
		return nil, errDeferred
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	s.cancel, s.done = cancel, make(chan struct{})
	s.mu.Unlock()
	defer func() {
		cancel()
		release()
		s.mu.Lock()
		close(s.done)
		s.cancel, s.done = nil, nil
		s.mu.Unlock()
	}()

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
		return nil, errInvalid
	}
	defer response.Body.Close()
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, context.Canceled
	}
	if response.StatusCode != http.StatusOK || response.ContentLength > MaxBytes {
		return nil, errInvalid
	}
	data, err := Normalise(response.Body)
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, context.Canceled
	}
	return data, err
}

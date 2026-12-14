package admin

import (
	"context"
	"net/http"
	"net/url"
	"sync"

	"antennarr/internal/catalog"
	"antennarr/internal/ingest"
)

// PortalWork allows a tune request to synchronously reclaim a manual refresh's
// upstream slot. SQLite updates run only after the network reservation is released.
type PortalWork struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func (w *PortalWork) Preempt() {
	if w == nil {
		return
	}
	w.mu.Lock()
	done := w.done
	if w.cancel != nil {
		w.cancel()
	}
	w.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (w *PortalWork) start(ctx context.Context) (context.Context, func()) {
	if w == nil {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	w.mu.Lock()
	w.cancel, w.done = cancel, done
	w.mu.Unlock()
	return ctx, func() {
		cancel()
		w.mu.Lock()
		w.cancel, w.done = nil, nil
		close(done)
		w.mu.Unlock()
	}
}

func (a *API) portal(w http.ResponseWriter, r *http.Request) {
	var cfg ingest.PortalAccount
	if !decode(w, r, &cfg) {
		return
	}
	if err := cfg.Normalise(); err != nil {
		failure(w, 400, err.Error())
		return
	}
	if !a.importing.CompareAndSwap(false, true) {
		failure(w, 409, "Another source import is active")
		return
	}
	defer a.importing.Store(false)
	id, err := a.Store.PortalAccountID(cfg)
	if err != nil {
		failure(w, 500, "Cannot read portal account")
		return
	}
	a.importPortal(w, r, id, cfg)
}

func (a *API) refreshPortal(w http.ResponseWriter, r *http.Request) {
	var v struct {
		AccountID int64 `json:"account_id"`
	}
	if !decode(w, r, &v) {
		return
	}
	if !a.importing.CompareAndSwap(false, true) {
		failure(w, 409, "Another source import is active")
		return
	}
	defer a.importing.Store(false)
	cfg, err := a.Store.PortalAccount(v.AccountID)
	if err != nil {
		failure(w, 404, "Portal account unavailable")
		return
	}
	a.importPortal(w, r, v.AccountID, cfg)
}

func (a *API) importPortal(w http.ResponseWriter, r *http.Request, id int64, cfg ingest.PortalAccount) {
	result, failureReason := a.savePortal(r.Context(), id, cfg)
	if failureReason != nil {
		failure(w, failureReason.status, failureReason.message)
		return
	}
	response(w, result)
}

type portalResult struct {
	AccountID int64 `json:"account_id"`
	Channels  int   `json:"channels"`
}

type portalFailure struct {
	status  int
	message string
}

func (a *API) savePortal(parent context.Context, id int64, cfg ingest.PortalAccount) (portalResult, *portalFailure) {
	return a.saveScopedPortal(parent, id, cfg, "", nil)
}

func (a *API) saveScopedPortal(parent context.Context, id int64, cfg ingest.PortalAccount, provenance string, persist func() (func(), bool)) (portalResult, *portalFailure) {
	if cfg.NeedsPlaylist() {
		return portalResult{}, &portalFailure{400, "Supply a subscriber playlist or REST credentials in the source list."}
	}
	u, _ := url.Parse(cfg.PortalURL)
	if a.PortalBudget == nil || a.Client == nil {
		return portalResult{}, &portalFailure{503, "Portal service unavailable"}
	}
	ctx, finish := a.PortalWork.start(parent)
	release, ok := a.PortalBudget(id, catalog.ProviderKey(u.Host), 1, false)
	if !ok {
		finish()
		return portalResult{}, &portalFailure{409, "Portal refresh deferred while connections are in use"}
	}
	channels, err := cfg.Channels(ctx, a.Client)
	release()
	wasCancelled := ctx.Err() != nil
	finish()
	if wasCancelled {
		return portalResult{}, &portalFailure{409, "Portal refresh interrupted by playback or cancellation"}
	}
	if err != nil {
		return portalResult{}, &portalFailure{502, err.Error()}
	}
	if persist != nil {
		unlock, ok := persist()
		if !ok {
			return portalResult{}, &portalFailure{409, "Provider import interrupted"}
		}
		defer unlock()
	}
	id, err = a.Store.SavePortalCatalogueFrom(cfg, channels, provenance)
	if err != nil {
		return portalResult{}, &portalFailure{500, "Could not save portal catalogue"}
	}
	return portalResult{id, len(channels)}, nil
}

package admin

// Manual ingestion is asynchronous and isolated from playback. Source material
// remains untrusted data; only normalised entries enter the shared catalogue.
import (
	"antennarr/internal/catalog"
	"antennarr/internal/ingest"
	"antennarr/internal/netguard"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ImportSubmission can also be used by an in-process Autofeed module.
// HTTP clients always get the manual origin and use admin authentication.
type ImportSubmission struct {
	Text           string       `json:"text"`
	Provenance     string       `json:"provenance"`
	Authorised     bool         `json:"authorised"`
	Origin         ImportOrigin `json:"-"`
	IdempotencyKey string       `json:"-"`
}

type ImportOrigin string

const (
	ImportManual     ImportOrigin = "manual"
	ImportAutofeed   ImportOrigin = "autofeed"
	maxQueuedImports              = 8
)

var (
	errImportMaintenance = errors.New("Maintenance is pending; try again shortly")
	errImportBusy        = errors.New("Another source import is active")
	errImportQueueFull   = errors.New("The import queue is full; try again shortly")
	errImportSave        = errors.New("Could not queue import")
	errImportInput       = errors.New("Enter a source list of up to 2 MiB and a label of up to 120 bytes")
	errImportPermission  = errors.New("Authorisation must be confirmed")
	errImportOrigin      = errors.New("Invalid import origin")
	errImportKey         = errors.New("Idempotency-Key must contain up to 200 visible ASCII characters without spaces")
)

type importTask struct {
	id     int64
	text   string
	origin ImportOrigin
}

type importQueue struct {
	mu      sync.Mutex
	running bool
	pending []importTask
}

func (a *API) importSources(w http.ResponseWriter, r *http.Request) {
	var submission ImportSubmission
	if !decode(w, r, &submission) {
		return
	}
	submission.Origin = ImportManual
	submission.IdempotencyKey = r.Header.Get("Idempotency-Key")
	job, err := a.SubmitImport(submission)
	if err != nil {
		status := http.StatusBadRequest
		switch err {
		case catalog.ErrImportKeyConflict, errImportBusy, errImportMaintenance:
			status = http.StatusConflict
		case errImportQueueFull:
			status = http.StatusTooManyRequests
		case errImportSave:
			status = http.StatusInternalServerError
		}
		failure(w, status, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", "/api/input/import/"+strconv.FormatInt(job.ID, 10))
	if job.State == "queued" || job.State == "running" {
		w.WriteHeader(http.StatusAccepted)
	}
	response(w, map[string]any{"job_id": job.ID, "state": job.State})
}

// SubmitImport queues work independent of the caller's request lifetime.
// A single worker takes an operations read lease for the entire batch. Raw
// source URLs are never persisted as import job metadata.
func (a *API) SubmitImport(v ImportSubmission) (catalog.ImportJob, error) {
	if len(v.Text) > 2<<20 || strings.TrimSpace(v.Text) == "" || len(v.Provenance) > 120 {
		return catalog.ImportJob{}, errImportInput
	}
	if !v.Authorised {
		return catalog.ImportJob{}, errImportPermission
	}
	if v.Origin == "" {
		v.Origin = ImportManual
	}
	if v.Origin != ImportManual && v.Origin != ImportAutofeed {
		return catalog.ImportJob{}, errImportOrigin
	}
	if len(v.IdempotencyKey) > 200 || strings.IndexFunc(v.IdempotencyKey, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return catalog.ImportJob{}, errImportKey
	}
	if !a.operations.TryRLock() {
		return catalog.ImportJob{}, errImportMaintenance
	}
	workerOwnsLease := false
	defer func() {
		if !workerOwnsLease {
			a.operations.RUnlock()
		}
	}()
	if a.maintenance.Load() {
		return catalog.ImportJob{}, errImportMaintenance
	}

	queue := &a.importQueue
	queue.mu.Lock()
	defer queue.mu.Unlock()
	// This mutex also serialises key lookup and transaction insertion.
	payload := string(v.Origin) + "\x00" + v.Text
	job, found, err := a.Store.FindImportReplay(v.IdempotencyKey, payload)
	if found || err == catalog.ErrImportKeyConflict {
		return job, err
	}
	if err != nil {
		return catalog.ImportJob{}, errImportSave
	}

	state := "running"
	if queue.running {
		if len(queue.pending) >= maxQueuedImports {
			return catalog.ImportJob{}, errImportQueueFull
		}
		state = "queued"
	} else if !a.importing.CompareAndSwap(false, true) {
		return catalog.ImportJob{}, errImportBusy
	}
	job, err = a.Store.CreateImportJob(string(v.Origin), state, v.IdempotencyKey, payload)
	if err != nil {
		if !queue.running {
			a.importing.Store(false)
		}
		return catalog.ImportJob{}, errImportSave
	}
	task := importTask{id: job.ID, text: v.Text, origin: v.Origin}
	if queue.running {
		queue.pending = append(queue.pending, task)
	} else {
		workerOwnsLease = true
		queue.running = true
		go a.workImports(task)
	}
	return job, nil
}

func (a *API) workImports(task importTask) {
	defer a.operations.RUnlock()
	queue := &a.importQueue
	for {
		if err := a.Store.RunQueuedImportJob(task.id); err != nil {
			if err := a.Store.FinishImportJob(task.id, "failed", 0, "Could not start import. Submit the list again."); err != nil {
				slog.Warn("queued import could not be started", "job_id", task.id)
			}
		} else {
			a.runImport(task)
		}
		queue.mu.Lock()
		if len(queue.pending) == 0 {
			queue.running = false
			a.importing.Store(false)
			queue.mu.Unlock()
			return
		}
		task = queue.pending[0]
		queue.pending[0] = importTask{}
		queue.pending = queue.pending[1:]
		queue.mu.Unlock()
	}
}

func (a *API) runImport(task importTask) {
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	label := "Manual URL import"
	message := "Reading manually submitted source pages"
	if task.origin == ImportAutofeed {
		label = "Autofeed URL import"
		message = "Reading source pages submitted by Autofeed"
	}
	job := a.Activity.Begin("manual_import", message, 0, 0)
	outcome := "failed"
	defer func() { job.Finish(outcome) }()
	client := a.Client
	if client == nil {
		client = netguard.Client(20 * time.Second)
	}
	report, err := (ingest.Resolver{Client: client}).ResolveLists(ctx, task.text)
	result := catalog.ImportResult{Pages: report.Pages, Duplicates: report.Duplicates, Warnings: report.Warnings, FailedItems: report.FailedItems}
	n := 0
	summary := "Could not process the submitted list."
	if err != nil {
		result.FailedItems = max(1, result.FailedItems)
		var problem ingest.ImportProblem
		if errors.As(err, &problem) {
			summary = problem.Error()
		}
		slog.Warn("source list import failed", "job_id", task.id, "pages", report.Pages, "reason", summary)
	} else {
		job.Stage("Saving queue entries and matching selected channels")
		var counts catalog.ImportCounts
		if len(report.Entries) > 0 {
			n, counts, err = a.Store.ImportWithCounts(report.Entries, label)
		}
		if err == nil && len(report.Portals) > 0 {
			processed, warnings, portalErr := a.importListPortals(ctx, report.Portals, &counts)
			n += processed
			result.FailedItems += len(report.Portals) - processed
			result.Warnings = append(result.Warnings, warnings...)
			err = portalErr
		} else if err != nil {
			result.FailedItems += len(report.Entries) - n + len(report.Portals)
		}
		result.AccountsAdded, result.AccountsExisting = counts.Added, counts.Existing
		switch {
		case err != nil:
			job.Detail("import", "local_catalogue_error", 0)
			summary = "Could not save imported entries. Check the application logs before retrying."
			if n > 0 {
				summary = fmt.Sprintf("Saved %d entries before an import database error. Retry the list to continue; existing entries are deduplicated.", n)
			}
		case n == 0:
			summary = strings.TrimSpace("No entries imported. " + strings.Join(result.Warnings, " "))
		default:
			outcome = "imported"
			// Keep the successful legacy summary format for pre-1.3 clients.
			encoded, _ := json.Marshal(result)
			summary = string(encoded)
		}
	}
	if err := a.Store.SaveImportResult(task.id, outcome, n, summary, result); err != nil {
		slog.Warn("import completion could not be saved", "job_id", task.id)
		if err := a.Store.FinishImportJob(task.id, outcome, n, summary); err != nil {
			slog.Warn("import state could not be saved", "job_id", task.id)
		}
	}
}

func (a *API) importStatus(w http.ResponseWriter, r *http.Request) {
	var job catalog.ImportJob
	var err error
	switch origin := ImportOrigin(r.URL.Query().Get("origin")); origin {
	case "":
		job, err = a.Store.LatestImportJob()
	case ImportManual, ImportAutofeed:
		job, err = a.Store.LatestImportJobForOrigin(string(origin))
	default:
		failure(w, http.StatusBadRequest, "Invalid import origin")
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		response(w, map[string]string{"state": "idle"})
		return
	}
	if err != nil {
		failure(w, 500, "Import status unavailable")
		return
	}
	// Legacy consumers understand one busy state.
	if job.State == "queued" {
		job.State = "running"
	}
	response(w, job)
}

func (a *API) importByID(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		failure(w, 400, "Invalid import ID")
		return
	}
	job, err := a.Store.ImportJob(id)
	if errors.Is(err, sql.ErrNoRows) {
		failure(w, 404, "Import not found")
		return
	}
	if err != nil {
		failure(w, 500, "Import status unavailable")
		return
	}
	response(w, job)
}

func (a *API) importHistory(w http.ResponseWriter, r *http.Request) {
	var offset uint64
	if raw := r.URL.Query().Get("offset"); raw != "" {
		var err error
		offset, err = strconv.ParseUint(raw, 10, 31)
		if err != nil {
			failure(w, 400, "Invalid page offset")
			return
		}
	}
	page, err := a.Store.ImportHistory(int(offset))
	if err != nil {
		failure(w, 500, "Import history unavailable")
		return
	}
	response(w, page)
}

func (a *API) importListPortals(ctx context.Context, accounts []ingest.PortalAccount, counts *catalog.ImportCounts) (int, []string, error) {
	return a.importScopedListPortals(ctx, accounts, counts, "", nil)
}

func (a *API) importScopedListPortals(ctx context.Context, accounts []ingest.PortalAccount, counts *catalog.ImportCounts, provenance string, persist func() (func(), bool)) (int, []string, error) {
	processed := 0
	warn := map[string]int{}
	for i, cfg := range accounts {
		if ctx.Err() != nil {
			warn["The import timed out. Retry these records."] += len(accounts) - i
			break
		}
		id, err := a.Store.PortalAccountID(cfg)
		if err != nil {
			return processed, nil, err
		}
		needsPlaylist := cfg.NeedsPlaylist()
		if id != 0 {
			saved, err := a.Store.PortalAccount(id)
			if errors.Is(err, sql.ErrNoRows) {
				warn["The saved account is blocked or retired."]++
				continue
			}
			if err != nil {
				return processed, nil, err
			}
			needsPlaylist = needsPlaylist && saved.NeedsPlaylist()
		}
		if needsPlaylist {
			if id == 0 || provenance != "" {
				if persist == nil {
					err = a.Store.RememberPortalFrom(cfg, provenance)
				} else {
					unlock, ok := persist()
					if !ok {
						return processed, nil, context.Canceled
					}
					err = a.Store.RememberPortalFrom(cfg, provenance)
					unlock()
				}
				if err != nil {
					return processed, nil, err
				}
			}
			warn["Supply an operator playlist URL or subscriber REST credentials in the list to load channels."]++
		} else if !cfg.NeedsPlaylist() {
			if _, problem := a.saveScopedPortal(ctx, id, cfg, provenance, persist); problem != nil {
				warn[problem.message]++
				continue
			}
		}
		if !needsPlaylist && cfg.NeedsPlaylist() && provenance != "" {
			unlock, ok := persist()
			if !ok {
				return processed, nil, context.Canceled
			}
			err = a.Store.RememberPortalFrom(cfg, provenance)
			unlock()
			if err != nil {
				return processed, nil, err
			}
		}
		processed++
		if id == 0 {
			counts.Added++
		} else {
			counts.Existing++
		}
	}
	messages := make([]string, 0, len(warn))
	for reason, n := range warn {
		messages = append(messages, fmt.Sprintf("MAC records affected (%d). %s", n, reason))
	}
	slices.Sort(messages)
	return processed, messages, nil
}

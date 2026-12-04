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
	"strings"
	"time"
)

func (a *API) importSources(w http.ResponseWriter, r *http.Request) {
	var v struct {
		Text       string `json:"text"`
		Provenance string `json:"provenance"`
		Authorised bool   `json:"authorised"`
	}
	if !decode(w, r, &v) {
		return
	}
	if len(v.Text) > 2<<20 || strings.TrimSpace(v.Text) == "" || len(v.Provenance) > 120 {
		failure(w, 400, "Enter a source list of up to 2 MiB and a label of up to 120 bytes")
		return
	}
	if !v.Authorised {
		failure(w, 400, "Authorisation must be confirmed")
		return
	}
	if !a.importing.CompareAndSwap(false, true) {
		failure(w, 409, "An import is already running")
		return
	}
	id, e := a.Store.StartImportJob()
	if e != nil {
		a.importing.Store(false)
		failure(w, 500, "Could not queue import")
		return
	}
	// Keep restore/backup excluded until the asynchronous import completes.
	if !a.operations.TryRLock() {
		a.importing.Store(false)
		if e := a.Store.FinishImportJob(id, "failed", 0, "Maintenance prevented the import; submit it again."); e != nil {
			slog.Warn("deferred import status could not be saved", "job_id", id)
		}
		failure(w, 409, "Maintenance is pending; try again shortly")
		return
	}
	go func() {
		defer a.operations.RUnlock()
		defer a.importing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
		defer cancel()
		job := a.Activity.Begin("manual_import", "Reading manually submitted source pages", 0, 0)
		outcome := "failed"
		defer func() { job.Finish(outcome) }()
		client := a.Client
		if client == nil {
			client = netguard.Client(20 * time.Second)
		}
		report, err := (ingest.Resolver{Client: client}).ResolveLists(ctx, v.Text)
		n := 0
		summary := "Could not process the submitted list."
		if err != nil {
			var problem ingest.ImportProblem
			if errors.As(err, &problem) {
				summary = problem.Error()
			}
			slog.Warn("manual list import failed", "job_id", id, "pages", report.Pages, "reason", summary)
		} else {
			job.Stage("Saving queue entries and matching selected channels")
			var counts catalog.ImportCounts
			if len(report.Entries) > 0 {
				n, counts, err = a.Store.ImportWithCounts(report.Entries, "Manual URL import")
			}
			if err == nil && len(report.Portals) > 0 {
				processed, warnings, portalErr := a.importListPortals(ctx, report.Portals, &counts)
				n += processed
				report.Warnings = append(report.Warnings, warnings...)
				err = portalErr
			}
			if err == nil && n == 0 {
				summary = "No entries imported. " + strings.Join(report.Warnings, " ")
			} else if err == nil {
				outcome = "imported"
				b, _ := json.Marshal(map[string]any{"accounts_added": counts.Added, "accounts_existing": counts.Existing, "pages": report.Pages, "duplicates": report.Duplicates, "warnings": report.Warnings})
				summary = string(b)
			} else {
				job.Detail("import", "local_catalogue_error", 0)
				summary = "Could not save imported entries. Check the application logs before retrying."
				if n > 0 {
					summary = fmt.Sprintf("Saved %d entries before an import database error. Retry the list to continue; existing entries are deduplicated.", n)
				}
			}
		}
		if e := a.Store.FinishImportJob(id, outcome, n, summary); e != nil {
			slog.Warn("import completion could not be saved", "job_id", id)
		}
		if e := a.Store.PruneImportJobs(); e != nil {
			slog.Warn("import history cleanup failed")
		}
	}()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	response(w, map[string]any{"job_id": id, "state": "running"})
}

func (a *API) importListPortals(ctx context.Context, accounts []ingest.PortalAccount, counts *catalog.ImportCounts) (int, []string, error) {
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
			if id == 0 {
				if err := a.Store.RememberPortal(cfg); err != nil {
					return processed, nil, err
				}
			}
			warn["Supply an operator playlist URL or subscriber REST credentials in the list to load channels."]++
		} else if !cfg.NeedsPlaylist() {
			if _, problem := a.savePortal(ctx, id, cfg); problem != nil {
				warn[problem.message]++
				continue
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

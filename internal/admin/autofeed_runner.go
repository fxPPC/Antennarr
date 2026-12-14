package admin

import (
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/ingest"
	"antennarr/internal/netguard"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const autofeedPoll = 5 * time.Second

var autofeedListID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func autofeedOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.Contains(raw, "#") ||
		len(raw) > 2048 || netguard.URL(u) != nil {
		return "", errors.New("invalid provider HTTPS destination")
	}
	host := strings.ToLower(u.Hostname())
	if port := u.Port(); port != "" && port != "443" {
		return "https://" + net.JoinHostPort(host, port), nil
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return "https://" + host, nil
}

func decodeAutofeedIndex(body []byte, origin string, now time.Time) ([]config.AutofeedList, error) {
	if len(body) > 1<<20 || !utf8.Valid(body) || checkModuleJSON(json.NewDecoder(bytes.NewReader(body)), 0) != nil {
		return nil, errors.New("invalid or oversized provider index")
	}
	var index struct {
		Lists *[]config.AutofeedList `json:"lists"`
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&index) != nil || d.Decode(new(any)) != io.EOF || index.Lists == nil || len(*index.Lists) > 1000 {
		return nil, errors.New("invalid provider index")
	}
	ids := make(map[string]bool, len(*index.Lists))
	for i := range *index.Lists {
		list := &(*index.Lists)[i]
		if ids[list.ID] || !autofeedListID.MatchString(list.ID) || list.Revision < 1 ||
			list.Revision > 2147483647 || list.Published.IsZero() || list.Published.After(now.Add(5*time.Minute)) {
			return nil, errors.New("invalid provider list descriptor")
		}
		ids[list.ID] = true
		switch list.Encoding {
		case "", "plain":
		case "base64":
			raw, err := base64.StdEncoding.Strict().DecodeString(list.URL)
			if err != nil || base64.StdEncoding.EncodeToString(raw) != list.URL || !utf8.Valid(raw) {
				return nil, errors.New("invalid Base64 list URL")
			}
			list.URL = string(raw)
		default:
			return nil, errors.New("unknown list URL encoding")
		}
		list.Encoding = ""
		target, err := autofeedOrigin(list.URL)
		if err != nil || target != origin {
			return nil, errors.New("list URL is outside the approved provider origin")
		}
	}
	return *index.Lists, nil
}

type autofeedTransport struct {
	next                 http.RoundTripper
	origin, token, exact string
	status               int
	retryAfter           string
}

func (t *autofeedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	origin, err := autofeedOrigin(req.URL.String())
	if err != nil || origin != t.origin || req.URL.String() != t.exact || req.Method != http.MethodGet {
		return nil, errors.New("request outside the approved provider feed")
	}
	copy := req.Clone(req.Context())
	copy.Header.Set("Authorization", "Bearer "+t.token)
	res, err := t.next.RoundTrip(copy)
	if err == nil {
		t.status, t.retryAfter = res.StatusCode, res.Header.Get("Retry-After")
	}
	return res, err
}

func (a *API) autofeedClient(c *config.AutofeedConnection, target string) (*http.Client, *autofeedTransport) {
	client := netguard.Client(30 * time.Second)
	// Production uses the IP-pinned transport already shared by the importer.
	// Tests can inject a trusted HTTP transport through the API.
	if a.Client != nil && a.Client.Transport != nil {
		client.Transport = a.Client.Transport
	}
	t := &autofeedTransport{next: client.Transport, origin: c.Origin, token: c.Token, exact: target}
	client.Transport = t
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client, t
}

func autofeedRetryAfter(value string, now time.Time) time.Time {
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil && seconds >= 0 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	at, _ := http.ParseTime(value)
	return at
}

func autofeedFail(f *config.AutofeedRuntime, now time.Time, status int, retry, reason string) {
	f.Reason = reason
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		f.AuthPaused = true
		f.Reason = "Provider rejected the connection. Update it or retry after restoring access."
		return
	}
	f.Failures = min(f.Failures+1, 8)
	later := now.Add(min(time.Duration(1<<f.Failures)*15*time.Second, time.Hour))
	for _, t := range []time.Time{later, autofeedRetryAfter(retry, now)} {
		if t.After(f.Next) {
			f.Next = t
		}
	}
}

func refreshAutofeedIndex(ctx context.Context, client *http.Client, raw string, f *config.AutofeedRuntime, origin string, now time.Time) error {
	headers := make(http.Header)
	if f.ETag != "" && f.Index != nil {
		headers.Set("If-None-Match", f.ETag)
	}
	response, err := netguard.RequestWithHeaders(ctx, client, http.MethodGet, raw, headers)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotModified && headers.Get("If-None-Match") != "" {
		f.Refreshed = now
		return nil
	}
	if response.StatusCode != http.StatusOK {
		return errors.New("provider index request failed")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil {
		return err
	}
	lists, err := decodeAutofeedIndex(body, origin, now)
	if err != nil {
		return err
	}
	f.Index, f.ETag, f.Refreshed = lists, response.Header.Get("ETag"), now
	return nil
}

func selectAutofeedList(f *config.AutofeedRuntime, now time.Time, maxAge time.Duration) (*config.AutofeedList, bool) {
	var selected *config.AutofeedList
	conflict := false
	if f.Seen == nil {
		f.Seen = make(map[string]config.AutofeedRevision)
	}
	for _, list := range f.Index {
		digest := sha256.Sum256([]byte(list.URL + "\x00" + list.Published.UTC().Format(time.RFC3339Nano)))
		signature := hex.EncodeToString(digest[:])
		seen := f.Seen[list.ID]
		if list.Revision == seen.Revision && signature != seen.Digest {
			conflict = true
			continue
		}
		if list.Revision < seen.Revision || list.Revision <= f.Completed[list.ID] {
			continue
		}
		if list.Revision > seen.Revision {
			// Bound durable state even when a provider rotates list IDs.
			if seen.Revision == 0 && len(f.Seen) >= 10000 {
				conflict = true
				continue
			}
			f.Seen[list.ID] = config.AutofeedRevision{Revision: list.Revision, Digest: signature}
		}
		if now.Sub(list.Published) > maxAge {
			continue
		}
		if selected == nil || list.Published.After(selected.Published) ||
			(list.Published.Equal(selected.Published) && list.ID < selected.ID) {
			candidate := list
			selected = &candidate
		}
	}
	return selected, conflict
}

// RunAutofeed runs one scheduler per server. The caller cancels and joins it
// before closing the catalogue.
func (a *API) RunAutofeed(ctx context.Context) {
	ticker := time.NewTicker(autofeedPoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		a.autofeedTick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *API) autofeedTick(parent context.Context) {
	a.settingsMu.Lock()
	state, err := config.LoadAutofeedModule(a.DataRoot)
	if err != nil || !state.Enabled || state.Module == nil || state.Module.Feed == nil {
		a.settingsMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	a.autofeedCancel = cancel
	generation := a.autofeedGeneration
	a.settingsMu.Unlock()
	defer func() {
		cancel()
		a.settingsMu.Lock()
		a.autofeedCancel = nil
		a.settingsMu.Unlock()
	}()
	if !a.operations.TryRLock() {
		return
	}
	defer a.operations.RUnlock()
	if a.maintenance.Load() {
		return
	}
	f := state.FeedState
	if f == nil {
		f = &config.AutofeedRuntime{}
		state.FeedState = f
	}
	commit := func() bool {
		a.settingsMu.Lock()
		defer a.settingsMu.Unlock()
		if ctx.Err() != nil || generation != a.autofeedGeneration {
			return false
		}
		if err := config.SaveAutofeedModule(a.DataRoot, state); err != nil {
			slog.Warn("Could not save Autofeed scheduler state")
			return false
		}
		return true
	}
	feed := state.Module.Feed
	provenance := "Autofeed connection " + state.Connection.ID
	now := time.Now()
	if f.Pending != nil {
		job, err := a.Store.ImportJobForKey(f.Pending.Key)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return
		}
		if job.State == "queued" || job.State == "running" {
			return
		}
		if job.State == "imported" {
			if f.Completed == nil {
				f.Completed = make(map[string]int)
			}
			f.Completed[f.Pending.List.ID] = f.Pending.List.Revision
			f.Failures = 0
		} else if job.State == "interrupted" {
			autofeedFail(f, time.Now(), 0, "", "Interrupted provider import will be retried")
		}
		if job.ID != 0 {
			f.JobID = job.ID
		}
		f.Pending = nil
		if !commit() {
			return
		}
	}
	if f.AuthPaused {
		return
	}
	queue, err := a.Store.QueuedAutofeedAccounts(provenance)
	if err != nil || queue >= feed.RefillThreshold {
		reason := "Queue reached the refill threshold"
		var count *int
		if err != nil {
			reason = "Provider queue count unavailable"
		} else {
			count = &queue
		}
		if f.Reason != reason || (count != nil && (f.Queue == nil || *f.Queue != queue)) {
			f.Queue, f.Reason = count, reason
			commit()
		}
		return
	}
	if now.Before(f.Next) {
		return
	}
	f.Queue = &queue
	indexCtx, finishIndex := context.WithTimeout(ctx, 30*time.Second)
	client, transport := a.autofeedClient(state.Connection, feed.URL)
	err = refreshAutofeedIndex(indexCtx, client, feed.URL, f, state.Connection.Origin, now)
	finishIndex()
	if err != nil {
		autofeedFail(f, now, transport.status, transport.retryAfter, "Provider index could not be refreshed")
		commit()
		return
	}
	maxAge, pacing := 10, 63
	if feed.MaxAgeDays != nil {
		maxAge = *feed.MaxAgeDays
	}
	if feed.PacingSeconds != nil {
		pacing = *feed.PacingSeconds
	}
	age := time.Duration(maxAge) * 24 * time.Hour
	list, conflict := selectAutofeedList(f, now, age)
	if list == nil {
		f.Reason = "No eligible provider list revision"
		if conflict {
			f.Reason = "Provider index contains conflicting revisions or too many tracked list IDs"
		}
		f.Next = now.Add(max(30*time.Second, time.Duration(pacing)*time.Second))
		commit()
		return
	}

	if !a.importing.CompareAndSwap(false, true) {
		f.Reason = "Waiting for the current import to finish"
		f.Next = now.Add(autofeedPoll)
		commit()
		return
	}
	defer a.importing.Store(false)
	queue, err = a.Store.QueuedAutofeedAccounts(provenance)
	now = time.Now()
	if err != nil || queue >= feed.RefillThreshold || now.Sub(list.Published) > age {
		return
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return
	}
	key := "autofeed-" + hex.EncodeToString(random[:])
	f.Pending = &config.AutofeedAttempt{List: *list, Key: key}
	f.LatestID, f.LatestRevision, f.Reason = list.ID, list.Revision, "Import in progress"
	f.Next = now.Add(time.Duration(pacing) * time.Second)
	if !commit() {
		return
	}
	job, err := a.Store.CreateImportJob(string(ImportAutofeed), "running", key, list.URL)
	if err != nil {
		autofeedFail(f, now, 0, "", "Could not start the provider import")
		commit()
		return
	}
	f.JobID = job.ID
	commit()
	client, transport = a.autofeedClient(state.Connection, list.URL)
	persist := func() (func(), bool) {
		a.settingsMu.Lock()
		if ctx.Err() != nil || generation != a.autofeedGeneration || time.Since(list.Published) > age {
			a.settingsMu.Unlock()
			return nil, false
		}
		return a.settingsMu.Unlock, true
	}
	ok, recorded := a.runAutofeedImport(ctx, job.ID, list.URL, provenance, client, persist)
	if !recorded {
		f.Reason = "Import outcome could not be recorded. Restart to reconcile the pending job."
		commit()
		return
	}
	if ok {
		if f.Completed == nil {
			f.Completed = make(map[string]int)
		}
		f.Completed[list.ID] = list.Revision
		f.Failures, f.Reason = 0, "Provider list imported"
	} else {
		autofeedFail(f, time.Now(), transport.status, transport.retryAfter, "Provider list import did not finish")
	}
	f.Pending = nil
	commit()
}

func (a *API) runAutofeedImport(parent context.Context, id int64, raw, provenance string, client *http.Client, persist func() (func(), bool)) (imported, recorded bool) {
	ctx, cancel := context.WithTimeout(parent, 75*time.Second)
	defer cancel()
	report, err := (ingest.Resolver{Client: client}).ResolveProviderList(ctx, raw)
	result := catalog.ImportResult{Pages: report.Pages, Duplicates: report.Duplicates, Warnings: report.Warnings, FailedItems: report.FailedItems}
	var count int
	outcome, summary := "failed", "Could not complete the authorised provider list import."
	if err == nil && ctx.Err() == nil {
		var counts catalog.ImportCounts
		if len(report.Entries) > 0 {
			if unlock, ok := persist(); ok {
				count, counts, err = a.Store.ImportWithCounts(report.Entries, provenance)
				unlock()
			} else {
				err = context.Canceled
			}
		}
		if err == nil && len(report.Portals) > 0 {
			var processed int
			var warnings []string
			processed, warnings, err = a.importScopedListPortals(ctx, report.Portals, &counts, provenance, persist)
			count += processed
			result.Warnings = append(result.Warnings, warnings...)
			result.FailedItems += len(report.Portals) - processed
		}
		result.AccountsAdded, result.AccountsExisting = counts.Added, counts.Existing
		if err == nil && ctx.Err() == nil && result.FailedItems == 0 {
			outcome = "imported"
			data, _ := json.Marshal(result)
			summary = string(data)
		}
	}
	if parent.Err() != nil {
		outcome, summary = "interrupted", "Provider import interrupted."
	}
	if saveErr := a.Store.SaveImportResult(id, outcome, count, summary, result); saveErr != nil {
		slog.Warn("Could not save Autofeed import result", "job_id", id)
		if finishErr := a.Store.FinishImportJob(id, outcome, count, summary); finishErr != nil {
			return false, false
		}
	}
	return outcome == "imported", true
}

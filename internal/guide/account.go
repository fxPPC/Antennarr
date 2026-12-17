// Short EPG is requested only for the actual stream ID on its rostered subscription.
package guide

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"antennarr/internal/catalog"
	"antennarr/internal/ingest"
	"antennarr/internal/netguard"
)

const maxShortRequests = 48

var errInvalidGuideResponse = errors.New("invalid guide response")

type guideHTTPStatus int

func (s guideHTTPStatus) Error() string {
	return "Guide source returned HTTP " + strconv.Itoa(int(s)) + "."
}
func shortStation(r *catalog.GuideRoster) string {
	if r.Station != "" {
		return r.Station
	}
	return "stream:" + r.StreamNumber
}

// Bulk XMLTV can be restricted to the individual subscription's package.
// Prefer accounts covering the most still-missing outputs, with bounded
// additional XMLTV downloads and one vote per upstream origin.
func (s *Service) addAlternateFeeds(run *refreshRun) error {
	type option struct {
		account int64
		missing int
	}
	var accounts []option
	if s.alternateAttempts == nil {
		s.alternateAttempts = map[int64]uint64{}
	}
	for id := range s.alternateAttempts {
		if _, present := run.in.alternates[id]; !present {
			delete(s.alternateAttempts, id)
		}
	}
	// A full alternate package can be large. Search these only for channels
	// missing part of the next day. Station requests can look further ahead.
	priority := map[string]int{}
	for id, c := range run.in.channels {
		priority[id] = dayPriority(run.coverageDepth(c))
	}
	for account, rows := range run.in.alternates {
		count := 0
		for _, r := range rows {
			count += priority[r.ChannelID]
		}
		if count > 0 {
			accounts = append(accounts, option{account, count})
		}
	}
	sort.Slice(accounts, func(i, j int) bool {
		a, b := s.alternateAttempts[accounts[i].account], s.alternateAttempts[accounts[j].account]
		if a != b {
			return a < b
		}
		if accounts[i].missing != accounts[j].missing {
			return accounts[i].missing > accounts[j].missing
		}
		return accounts[i].account < accounts[j].account
	})
	byHost := map[string]int{}
	added := 0
	for _, o := range accounts {
		rows := run.in.alternates[o.account]
		host := catalog.ProviderKey(rows[0].Provider)
		if byHost[host] >= 2 || run.cooldown[host] || rows[0].Limit < 1 {
			continue
		}
		raw, err := s.xmltvURL(o.account)
		if errors.Is(err, sql.ErrNoRows) || (raw == "" && err == nil) {
			continue
		}
		if err != nil {
			return err
		}
		j := &job{priority: 1, alternate: true, owner: &rows[0], url: raw, account: o.account, limit: rows[0].Limit, origin: host, budgetProvider: host}
		for _, r := range rows {
			j.addRoster(run.in.channels[r.ChannelID], r)
		}
		run.in.jobs = append(run.in.jobs, j)
		s.alternateSequence++
		s.alternateAttempts[o.account] = s.alternateSequence
		byHost[host]++
		added++
		if added == 8 {
			break
		}
	}
	return nil
}

const daySeconds = 24 * 60 * 60

// Some bulk guides end at the second broadcast day even when the same
// account's station table covers a week. Leave headroom over three days.
const refillDepth = 3*daySeconds + 12*60*60

func dayPriority(depth int64) int {
	switch {
	case depth == 0:
		return 2
	case depth <= daySeconds: // Stop is exclusive.
		return 1
	default:
		return 0
	}
}

func continuousDepth(rows []Programme, now int64) int64 {
	end := now
	for _, p := range rows {
		if p.Start > end {
			break
		}
		end = max(end, p.Stop)
	}
	return end - now
}

func (run *refreshRun) coverageDepth(c *channelInput) int64 {
	depth := continuousDepth(c.old.Schedule, run.now)
	for _, candidate := range run.choices[c.ch.ID] {
		if c.pin == "" || c.pin == candidate.ID {
			depth = max(depth, continuousDepth(candidate.programmes, run.now))
		}
	}
	return depth
}

func (s *Service) addShortJobs(run *refreshRun) {
	type need struct {
		c     *channelInput
		depth int64
	}
	// A user can select another known station on the same tuner. Include
	// its subscribed stream when looking up listings for a pinned channel.
	for _, source := range run.in.channels {
		for _, r := range source.short {
			host := catalog.ProviderKey(r.Provider)
			origin := run.origins[host]
			if origin == "" {
				origin = host
			}
			for _, id := range run.in.pins[stationID(origin, shortStation(&r))] {
				target := run.in.channels[id]
				if source.ch.ProfileID == target.ch.ProfileID && source.ch.ID != id && r.ChannelID == source.ch.ID {
					target.short = append(target.short, r)
				}
			}
		}
	}
	// While bulk reads are capped, use the station reserve to try a
	// different subscription sooner for gaps in the next broadcast day.
	bulkLimited := s.traffic.remaining(time.Now(), true) == 0
	var needs []need
	for _, c := range run.in.channels {
		if len(c.short) == 0 {
			c.old.RefillBusy = false
			continue
		}
		depth := run.coverageDepth(c)
		if depth >= refillDepth {
			c.old.RefillBusy = false
			continue
		}
		interval := int64(15 * 60)
		switch {
		case bulkLimited && depth <= daySeconds:
			interval = 3 * 60
		case depth > 36*60*60:
			interval = 6 * 60 * 60
		case depth > daySeconds:
			interval = 2 * 60 * 60
		}
		if c.old.ExtendedPending {
			interval = 60
		}
		if c.old.ShortChecked <= run.now-interval {
			needs = append(needs, need{c, depth})
		}
	}
	sort.Slice(needs, func(i, j int) bool {
		a, b := needs[i], needs[j]
		if ap, bp := dayPriority(a.depth), dayPriority(b.depth); ap != bp {
			return ap > bp
		}
		// Fill tomorrow's rolling margin before searching later days.
		if nearA, nearB := a.depth <= 36*60*60, b.depth <= 36*60*60; nearA != nearB {
			return nearA
		}
		if a.c.old.ShortChecked != b.c.old.ShortChecked {
			return a.c.old.ShortChecked < b.c.old.ShortChecked
		}
		if a.depth != b.depth {
			return a.depth < b.depth
		}
		return a.c.ch.ID < b.c.ch.ID
	})
	for index, n := range needs {
		c := n.c
		busy := false
		selected := false
		for _, row := range run.stationAccounts(c) {
			host := catalog.ProviderKey(row.Provider)
			origin := run.origins[host]
			if origin == "" {
				origin = host
			}
			id := shortStation(&row)
			if c.pin != "" && c.pin != stationID(origin, id) {
				continue
			}
			if row.Limit < 1 || (s.Budget != nil && !s.Budget.CanReserveGuide(row.Account, host, row.Limit)) {
				busy = true
				continue
			}
			selected = true
			run.in.jobs = append(run.in.jobs, &job{short: &row, extended: c.old.ExtendedPending && row.StreamID == c.old.LastStream, account: row.Account, limit: row.Limit, origin: origin, budgetProvider: host,
				scope: map[string]bool{c.ch.ProfileID: true}, targets: map[string]bool{c.ch.ID: true}, ids: map[string]map[string]bool{id: {c.ch.ID: true}}})
			run.stationRequests++
			break
		}
		c.old.RefillBusy = !selected && busy
		if c.old.RefillBusy {
			run.deferred = true
			c.reason = errGuideBusy.Error()
			c.attempted = true
		}
		if len(run.in.jobs)-run.index >= maxShortRequests {
			run.backlog = run.backlog || index+1 < len(needs)
			break
		}
	}
}

func (c *channelInput) noteIssue(origin, msg string) {
	detail := origin + " · " + msg
	if len(c.issues) < 8 && !slices.Contains(c.issues, detail) {
		c.issues = append(c.issues, detail)
	}
}

func (run *refreshRun) recordAttempt(j *job, err error) {
	msg := ""
	if err == nil {
		run.successes++
	} else if errors.Is(err, errGuideBusy) || errors.Is(err, errGuideChanged) {
		msg = errGuideBusy.Error()
		if errors.Is(err, errGuideChanged) {
			msg = errGuideChanged.Error()
		}
		run.deferred = true
	} else {
		run.failures++
		if run.failureClasses == nil {
			run.failureClasses = make(map[string]int)
		}
		kind := guideFailureClass(err)
		run.failureClasses[kind]++
		switch kind {
		case "transport_error":
			msg = "The guide connection failed."
		case "parse_error":
			msg = "The guide data could not be parsed."
		case "invalid_response":
			msg = "The source returned an invalid guide response."
		default:
			msg = "Guide source could not be read."
		}
		var status guideHTTPStatus
		if errors.As(err, &status) {
			msg = status.Error()
		}
		var limit xmltvLimit
		if errors.As(err, &limit) {
			msg = limit.Error()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			msg = "Guide source timed out."
		}
	}
	for id, c := range run.in.channels {
		if !j.profiles[c.ch.ProfileID] && !j.targets[id] {
			continue
		}
		c.attempted = true
		if msg != "" {
			c.reason = msg
			c.noteIssue(j.origin, msg)
		}
		if j.short == nil {
			continue
		}
		// Capacity can change after a station lookup is queued. Bulk feed
		// diagnostics are shared by channels and cannot identify this outcome.
		c.old.RefillBusy = errors.Is(err, errGuideBusy)
		if !c.old.RefillBusy && !errors.Is(err, errGuideChanged) {
			c.old.ExtendedPending = false
			c.old.ShortChecked = run.now
			if !j.extended {
				if slices.Contains(c.old.TriedStreams, j.short.StreamID) {
					c.old.TriedStreams = nil // All currently available alternatives had their turn.
				}
				c.old.TriedStreams = append(c.old.TriedStreams, j.short.StreamID)
			}
			c.old.LastStream = j.short.StreamID
		}
	}
}

// Some subscriptions return just the current show or an empty short EPG,
// yet publish a longer station schedule through the player data-table API.
// Both actions share one request budget and the same roster association.
func (run *refreshRun) considerExtended(j *job, stations map[string]*station, err error) {
	if j.short == nil || j.extended {
		return
	}
	if err != nil && !errors.Is(err, errInvalidGuideResponse) && !errors.Is(err, guideHTTPStatus(404)) && !errors.Is(err, guideHTTPStatus(405)) {
		return
	}
	if st := stations[shortStation(j.short)]; st != nil && continuousDepth(st.programmes, run.now) >= refillDepth {
		return
	}
	for ch := range j.targets {
		run.in.channels[ch].old.ExtendedPending = true
	}
	if run.stationRequests >= maxShortRequests {
		run.backlog = true
		return
	}
	next := *j
	next.extended = true
	run.in.jobs = append(run.in.jobs, &next)
	run.stationRequests++
}

// Xtream titles and descriptions may be base64 or plain UTF-8. Accept a
// decoded value only when it is valid text, so a plain title survives intact.
func epgText(raw string, limit int) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 2*limit {
		return ""
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		data, err := enc.DecodeString(raw)
		if err == nil && utf8.Valid(data) && strings.IndexFunc(string(data), func(r rune) bool { return !unicode.IsPrint(r) && !unicode.IsSpace(r) }) < 0 {
			return bounded(string(data), limit)
		}
	}
	return bounded(raw, limit)
}

func (s *Service) shortGuide(ctx context.Context, j *job, account ingest.Entry, now int64) (map[string]*station, string, error) {
	row := j.short
	u, err := url.Parse(strings.TrimRight(account.Endpoint, "/") + "/player_api.php")
	if err != nil || netguard.URL(u) != nil || u.User != nil || catalog.ProviderKey(u.Host) != j.budgetProvider || account.Username == "" || account.Password == "" {
		return nil, "", errors.New("invalid guide subscription")
	}
	q := u.Query()
	action := "get_short_epg"
	if j.extended {
		action = "get_simple_data_table"
	} else {
		q.Set("limit", "96")
	}
	q.Set("action", action)
	q.Set("stream_id", row.StreamNumber)

	q.Set("username", account.Username)
	q.Set("password", account.Password)
	u.RawQuery = q.Encode()

	resp, err := s.getSource(ctx, u.String())
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", guideHTTPStatus(resp.StatusCode)
	}
	limit := int64(1 << 20)
	rowLimit := 512
	if j.extended {
		limit = 4 << 20
		rowLimit = 2048
	}
	data, err := io.ReadAll(io.LimitReader(contextReader{ctx, resp.Body}, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > limit {
		return nil, "", errInvalidGuideResponse
	}
	var response struct {
		Listings []struct {
			Start       json.Number `json:"start_timestamp"`
			Stop        json.Number `json:"stop_timestamp"`
			Title       string      `json:"title"`
			Description string      `json:"description"`
		} `json:"epg_listings"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, "", errors.Join(errInvalidGuideResponse, errGuideParse)
	}
	if response.Listings == nil || len(response.Listings) > rowLimit {
		return nil, "", errInvalidGuideResponse
	}
	id := shortStation(row)
	st := &station{id: id, names: []string{row.Name}}
	for _, listing := range response.Listings {
		start, e1 := listing.Start.Int64()
		stop, e2 := listing.Stop.Int64()
		if e1 != nil || e2 != nil || start < now-2*86400 || stop <= now || stop <= start || stop-start > 2*86400 || start > now+int64(horizon.Seconds()) {
			continue
		}
		title := epgText(listing.Title, 1024)
		if title == "" {
			continue
		}
		st.programmes = append(st.programmes, Programme{Start: start, Stop: stop, Title: title, Description: epgText(listing.Description, 8192)})
	}
	if err := normaliseStation(st, now); err != nil {
		return nil, "", err
	}
	return map[string]*station{id: st}, j.origin, nil
}

func extendStation(a, b Candidate, now int64) Candidate {
	a.programmes = append([]Programme(nil), a.programmes...)
	// The XMLTV record has priority when the same station supplies both APIs.
	// Use the short schedule to fill only otherwise unoccupied slots.
	for _, p := range b.programmes {
		if len(a.programmes) >= 4096 {
			break
		}
		i := sort.Search(len(a.programmes), func(i int) bool { return a.programmes[i].Stop > p.Start })
		if i < len(a.programmes) && a.programmes[i].Start < p.Stop {
			continue
		}
		a.programmes = append(a.programmes, Programme{})
		copy(a.programmes[i+1:], a.programmes[i:])
		a.programmes[i] = p
	}
	a.Now, a.Next = nowNext(a.programmes, now)
	return a
}

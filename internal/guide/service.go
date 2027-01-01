package guide

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"

	"strings"
	"sync"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/ingest"
	"antennarr/internal/moderation"
	"antennarr/internal/netguard"
)

type Service struct {
	lastGuideWarning   string
	lastGuideWarningAt time.Time
	store              *catalog.Store
	client             *http.Client
	Budget             *budget.Budget
	wake               chan struct{}
	mu                 sync.Mutex
	cancel             context.CancelFunc
	retryNeeded        bool
	disabled           bool
	refreshRequested   bool
	networkDone        chan struct{}
	resume             *refreshRun
	bulk               bulkCache
	traffic            guideTraffic
	generation         uint64
	retryAt            time.Time
	alternateSequence  uint64
	alternateAttempts  map[int64]uint64
}

func New(store *catalog.Store, client *http.Client) (*Service, error) {
	if store == nil || client == nil {
		return nil, errors.New("guide requires catalogue and HTTP client")
	}
	return &Service{store: store, client: client, wake: make(chan struct{}, 1)}, nil
}

// SetDisabled suspends guide work across all tuners without changing their
// individual preferences or deleting saved schedules and station pins.
func (s *Service) SetDisabled(disabled bool) {
	s.mu.Lock()
	if s.disabled == disabled {
		s.mu.Unlock()
		return
	}
	s.disabled = disabled
	s.generation++
	s.resume = nil
	s.retryNeeded = false
	s.refreshRequested = false
	done := s.networkDone
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	if disabled {
		if done != nil {
			<-done
		}
	} else {
		s.Trigger()
	}
}

func (s *Service) isDisabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.disabled
}

// PreferencesChanged cancels obsolete downloads and rebuilds the guide work plan.
func (s *Service) PreferencesChanged() { s.changed() }

func (s *Service) changed() {
	s.requestRefresh(false)
}

func (s *Service) requestRefresh(fresh bool) {
	s.mu.Lock()
	if s.disabled {
		s.mu.Unlock()
		return
	}
	s.refreshRequested = s.refreshRequested || fresh
	s.generation++
	s.resume = nil
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.Trigger()
}
func (s *Service) Trigger() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *Service) Run(ctx context.Context) {
	s.Trigger()
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-retry:
		}
		_ = s.refresh(ctx, false)
		s.mu.Lock()
		delay := 15 * time.Minute
		if s.retryNeeded {
			delay = time.Minute
			if !s.retryAt.IsZero() {
				delay = time.Until(s.retryAt)
			}
		}
		s.mu.Unlock()
		retry = time.After(delay)
	}
}

// Live playback can cancel and reclaim a background metadata reservation.
func (s *Service) Preempt() {
	s.mu.Lock()
	done := s.networkDone
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

type snapshot struct {
	Logo *stationLogo `json:"logo,omitempty"`

	RefillBusy      bool        `json:"refill_busy,omitempty"`
	SourceIssues    []string    `json:"source_issues,omitempty"`
	Schedule        []Programme `json:"schedule"`
	Candidates      []Candidate `json:"candidates"`
	Conflict        bool        `json:"conflict"`
	Checked         int64       `json:"checked"`
	LastSuccess     int64       `json:"last_success,omitempty"`
	Reason          string      `json:"reason,omitempty"`
	ShortChecked    int64       `json:"short_checked,omitempty"`
	LastStream      int64       `json:"last_stream,omitempty"`
	TriedStreams    []int64     `json:"tried_streams,omitempty"`
	ExtendedPending bool        `json:"extended_pending,omitempty"`
}
type job struct {
	turn                        uint64
	priority                    int
	url, origin, budgetProvider string
	account                     int64
	limit                       int
	profiles                    map[string]bool
	ids                         map[string]map[string]bool
	names                       map[string]map[string]bool
	scope                       map[string]bool
	targets                     map[string]bool
	owner                       *catalog.GuideRoster
	short                       *catalog.GuideRoster
	extended                    bool
	alternate                   bool
}
type channelInput struct {
	issues     []string
	ch         catalog.Channel
	pin        string
	old        snapshot
	reason     string
	attempted  bool
	matched    bool
	freshMatch bool
	short      []catalog.GuideRoster
	available  bool
}
type inputs struct {
	channels     map[string]*channelInput
	feeds        map[string]string
	jobs         []*job
	alternates   map[int64][]catalog.GuideRoster
	labels       map[string]map[string][]string
	knownIDs     map[string]map[string][]string
	displayIndex map[string]map[string][]string
	callsignIDs  map[string]map[string][]string
	localIDs     map[stationHintKey][]string
	pins         map[string][]string
}

func (s *Service) inputs(ctx context.Context) (inputs, error) {
	in := inputs{
		channels: map[string]*channelInput{}, feeds: map[string]string{},
		labels: map[string]map[string][]string{}, knownIDs: map[string]map[string][]string{},
		displayIndex: map[string]map[string][]string{}, callsignIDs: map[string]map[string][]string{}, pins: map[string][]string{}, alternates: map[int64][]catalog.GuideRoster{},
	}
	channels, e := s.store.ActiveChannels()
	if e != nil {
		return in, e
	}
	profiles, e := s.store.Profiles()
	if e != nil {
		return in, e
	}
	guideEnabled := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		guideEnabled[p.ID] = p.Enabled && !p.GuidesDisabled
	}
	for _, ch := range channels {
		if ch.Enabled && guideEnabled[ch.ProfileID] {
			in.channels[ch.ID] = &channelInput{ch: ch}
			if ids := catalog.ConfiguredCallsignIDs(ch); len(ids) > 0 {
				if in.callsignIDs[ch.ProfileID] == nil {
					in.callsignIDs[ch.ProfileID] = map[string][]string{}
				}
				for _, id := range ids {
					addLabel(in.callsignIDs[ch.ProfileID], id, ch.ID)
				}
			}
			idx := in.labels[ch.ProfileID]
			if idx == nil {
				idx = map[string][]string{}
				in.labels[ch.ProfileID] = idx
			}
			for _, name := range append([]string{ch.Station, ch.Name}, ch.Aliases...) {
				name = norm(name)
				if name != "" && !strings.HasPrefix(name, "-") && name != "@guide" {
					addLabel(idx, name, ch.ID)
					if ch.Station == "" && ch.Region != "" {
						if key := catalog.GuideDisplayKey(name); key != "" {
							if in.displayIndex[key] == nil {
								in.displayIndex[key] = map[string][]string{}
							}
							addLabel(in.displayIndex[key], ch.ProfileID, ch.ID)
						}
					}
				}
			}
		}
	}
	rows, e := s.store.DB.QueryContext(ctx, "SELECT g.channel_id,g.pin,g.snapshot FROM guide_channels g JOIN active_channels c ON c.id=g.channel_id WHERE c.enabled=1")
	if e != nil {
		return in, e
	}
	for rows.Next() {
		var id, pin, data string
		if e = rows.Scan(&id, &pin, &data); e != nil {
			rows.Close()
			return in, e
		}
		if c := in.channels[id]; c != nil {
			c.pin = pin
			if pin != "" {
				in.pins[pin] = append(in.pins[pin], id)
			}
			if e = json.Unmarshal([]byte(data), &c.old); e != nil {
				rows.Close()
				return in, e
			}
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return in, e
	}
	rows, e = s.store.DB.QueryContext(ctx, "SELECT f.profile_id,f.url FROM guide_feeds f JOIN output_profiles p ON p.id=f.profile_id WHERE p.enabled=1 ORDER BY f.profile_id")
	if e != nil {
		return in, e
	}
	byURL := map[string]*job{}
	for rows.Next() {
		var profile, raw string
		if e = rows.Scan(&profile, &raw); e != nil {
			rows.Close()
			return in, e
		}
		if !guideEnabled[profile] {
			continue
		}
		in.feeds[profile] = raw
		j := byURL[raw]
		if j == nil {
			u, _ := url.Parse(raw)
			j = &job{url: raw, origin: catalog.ProviderKey(u.Host), profiles: map[string]bool{}}
			in.jobs = append(in.jobs, j)
			byURL[raw] = j
		}
		j.profiles[profile] = true
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return in, e
	}
	roster, e := s.store.GuideRosters(ctx)
	if e != nil {
		return in, e
	}
	// A feed explicitly configured on two tuners, an operator-listed portal
	// guide and a user-supplied feed can all refer to the very same URL.
	providers := map[string]*job{}
	portalURLs := map[int64]string{}
	for _, r := range roster {
		c := in.channels[r.ChannelID]
		if c == nil {
			continue
		}
		if r.MappedOnly {
			if r.StreamNumber != "" && catalog.GuideAllowed(c.ch, r.Station, r.Name) {
				c.short = append(c.short, r)
				c.available = true
			}
			continue
		}
		if r.Station != "" {
			if in.knownIDs[c.ch.ProfileID] == nil {
				in.knownIDs[c.ch.ProfileID] = map[string][]string{}
			}
			addLabel(in.knownIDs[c.ch.ProfileID], norm(r.Station), r.ChannelID)
		}
		host := catalog.ProviderKey(r.Provider)
		var j *job
		var raw string
		switch r.Kind {
		case "direct":
			raw = r.PlaylistGuide
			if raw == "" {
				continue
			}
		case "xtream":
			if r.StreamNumber != "" {
				c.short = append(c.short, r)
			}
			if r.PlaylistGuide != "" {
				raw = r.PlaylistGuide
				break
			}
			j = providers[host]
			if j == nil {
				raw, e = s.xmltvURL(r.Account)
				if e != nil {
					if errors.Is(e, sql.ErrNoRows) {
						continue
					}
					return in, e
				}
				if raw == "" {
					continue
				}
			}
		case "portal":
			var ok bool
			raw, ok = portalURLs[r.Account]
			if !ok {
				cfg, err := s.store.PortalAccount(r.Account)
				if err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						continue
					}
					return in, err
				}
				raw = cfg.XMLTV()
				portalURLs[r.Account] = raw
			}
			if raw == "" {
				continue
			}
		default:
			continue
		}
		if j == nil {
			j = byURL[raw]
			if j == nil {
				u, err := url.Parse(raw)
				if err != nil || netguard.URL(u) != nil {
					continue
				}
				j = &job{url: raw, origin: catalog.ProviderKey(u.Host)}
				in.jobs = append(in.jobs, j)
				byURL[raw] = j
			}
			if j.account == 0 {
				j.account = r.Account
				j.owner = &r
				j.limit = r.Limit
				j.budgetProvider = host
			}
			if r.Kind == "xtream" && r.PlaylistGuide == "" {
				providers[host] = j
			}
		}
		if r.Kind == "xtream" && r.PlaylistGuide == "" && j.account != r.Account {
			in.alternates[r.Account] = append(in.alternates[r.Account], r)
		}
		j.addRoster(c, r)
	}

	var hints []catalog.GuideStationHint
	if len(in.jobs) > 0 {
		var err error
		hints, err = s.store.GuideStationHints(ctx)
		if err != nil {
			return in, err
		}
		in.addStationHints(hints)
	}
	return in, nil
}
func (s *Service) xmltvURL(account int64) (string, error) {
	sec, err := s.store.AccountSecret(account)
	if err != nil {
		return "", err
	}
	return accountXMLTV(sec), nil
}
func accountXMLTV(sec ingest.Entry) string {
	u, err := url.Parse(strings.TrimRight(sec.Endpoint, "/") + "/xmltv.php")
	if err != nil || netguard.URL(u) != nil || sec.Username == "" || sec.Password == "" {
		return ""
	}
	q := u.Query()
	q.Set("username", sec.Username)
	q.Set("password", sec.Password)
	u.RawQuery = q.Encode()
	return u.String()
}
func (j *job) addRoster(c *channelInput, r catalog.GuideRoster) {
	c.available = true
	if j.ids == nil {
		j.ids = map[string]map[string]bool{}
		j.names = map[string]map[string]bool{}
	}
	if r.Station != "" {
		addTarget(j.ids, r.Station, r.ChannelID)
	}
	if j.targets == nil {
		j.targets = map[string]bool{}
	}
	j.targets[r.ChannelID] = true
	if j.scope == nil {
		j.scope = map[string]bool{}
	}
	j.scope[c.ch.ProfileID] = true
	for _, name := range append([]string{r.Name, c.ch.Name, c.ch.Station}, c.ch.Aliases...) {
		if name != "" && !strings.HasPrefix(name, "-") && name != "@guide" {
			addTarget(j.names, norm(name), r.ChannelID)
		}
	}
}

func addLabel(idx map[string][]string, key, id string) {
	for _, existing := range idx[key] {
		if existing == id {
			return
		}
	}
	idx[key] = append(idx[key], id)
}
func addTarget(index map[string]map[string]bool, key, id string) {
	if index[key] == nil {
		index[key] = map[string]bool{}
	}
	index[key][id] = true
}
func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// Signed XMLTV URLs and account credentials must not appear in the Referer
// header when a provider redirects a metadata request to its CDN.
func (s *Service) getSource(ctx context.Context, raw string) (*http.Response, error) {
	client := *s.client
	original := s.client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		req.Header.Del("Referer")
		if len(via) >= 3 || netguard.URL(req.URL) != nil {
			return errors.New("invalid guide redirect")
		}
		if original != nil {
			return original(req, via)
		}
		return nil
	}
	resp, err := netguard.Request(ctx, &client, http.MethodGet, raw)
	if err != nil {
		return nil, errors.Join(errGuideTransport, err)
	}
	countGuideBody(ctx, resp)
	return resp, nil
}

func bulkSubscriptionURL(sub catalog.GuideSubscription, kind string) string {
	if sub.Advertised == "" && kind == "xtream" {
		return accountXMLTV(sub.Account)
	}
	return sub.Advertised
}

func (s *Service) guideAccess(ctx context.Context, j *job, owner *catalog.GuideRoster) (catalog.GuideSubscription, error) {
	subscription, err := s.store.GuideSubscription(ctx, *owner)
	if errors.Is(err, sql.ErrNoRows) {
		s.Trigger()
		return subscription, errGuideChanged
	}
	if err != nil {
		return subscription, err
	}
	if j.short == nil {
		if j.url != bulkSubscriptionURL(subscription, owner.Kind) {
			s.Trigger()
			return subscription, errGuideChanged
		}
	}
	if subscription.Limit < 1 {
		return subscription, errGuideBusy
	}
	return subscription, nil
}

func (s *Service) fetch(ctx context.Context, j *job, now int64, selectStation stationSelector) (map[string]*station, string, error) {
	windowed := j.short == nil && j.owner != nil && j.owner.Kind == "xtream" && j.owner.PlaylistGuide == "" && len(j.profiles) == 0
	stations, origin, err := s.fetchOnce(ctx, j, now, selectStation, windowed)
	if limit, ok := ctx.Value(limitKey{}).(*transferLimit); ok && limit.exhausted {
		return nil, "", errGuideBacklog
	}
	if windowed && ctx.Err() == nil && retryDefaultXMLTV(err) {
		// Recheck the subscription, pacing, and connection budget for the smaller request.
		return s.fetchOnce(ctx, j, now, selectStation, false)
	}
	return stations, origin, err
}

func (s *Service) fetchOnce(ctx context.Context, j *job, now int64, selectStation stationSelector, windowed bool) (map[string]*station, string, error) {
	timeout := 35 * time.Second
	if j.short != nil {
		timeout = 7 * time.Second
	}
	if tr, ok := s.client.Transport.(*moderation.Transport); ok && !tr.ObserveOnly {
		ctx = moderation.WithTransferTimeout(ctx, timeout)
		// Allow the configured interval and jitter before starting transfer.
		timeout += 2*time.Second*time.Duration(tr.Settings().CheckAPISeconds) + 5*time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	limit := j.limit
	var subscription catalog.GuideSubscription
	owner := j.owner
	if j.short != nil {
		owner = j.short
	}
	if owner != nil {
		var err error
		subscription, err = s.guideAccess(ctx, j, owner)
		if err != nil {
			return nil, "", err
		}
		limit = subscription.Limit
		if _, paced := s.client.Transport.(*moderation.Transport); paced {
			ctx = moderation.WithTransferCheck(ctx, func(admitted context.Context) error {
				current, err := s.guideAccess(admitted, j, owner)
				if err != nil {
					return err
				}
				// A station request URL has already been built using its
				// credential pair. Release it if the subscription was renewed.
				before, after := subscription.Account, current.Account
				if before.Endpoint != after.Endpoint || before.Username != after.Username || before.Password != after.Password {
					s.Trigger()
					return errGuideChanged
				}
				if s.Budget != nil && s.Budget.AccountUsage(owner.Account) > current.Limit {
					return errGuideBusy
				}
				return nil
			})
		}
	}
	if s.Budget != nil {
		account := j.account
		if account == 0 {
			account = -1
			limit = 1
		}
		provider := j.budgetProvider
		if provider == "" {
			provider = j.origin
		}
		release, ok := s.Budget.ReserveGuide(account, provider, limit)
		if !ok {
			return nil, "", errGuideBusy
		}
		defer release()
	}
	if j.short != nil {
		return s.shortGuide(ctx, j, subscription.Account, now)
	}
	raw := j.url
	if windowed {
		// guideAccess has verified this automatically generated account URL.
		u, err := url.Parse(raw)
		if err != nil {
			return nil, "", errInvalidGuideResponse
		}
		q := u.Query()
		q.Set("prev_days", "1")
		q.Set("next_days", strconv.Itoa(int(horizon/(24*time.Hour))))
		u.RawQuery = q.Encode()
		raw = u.String()
	}
	resp, e := s.getSource(ctx, raw)
	if e != nil {
		return nil, "", e
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", guideHTTPStatus(resp.StatusCode)
	}
	if selectStation != nil && resp.ContentLength > maxAccountGuideBytes {
		return nil, "", errAccountGuideBytes
	}
	if selectStation == nil && resp.ContentLength > maxGuideBytes {
		return nil, "", errXMLTVBytes
	}
	// A newly grown or previously unseen response can be too large even
	// when the estimate fitted. Close it before reading a partial document.
	if budget, ok := ctx.Value(limitKey{}).(*transferLimit); ok && resp.ContentLength > budget.remaining {
		budget.exhausted = true
		budget.required = resp.ContentLength
		return nil, "", errGuideBacklog
	}
	origin := j.origin
	if resp.Request != nil && resp.Request.URL != nil {
		origin = catalog.ProviderKey(resp.Request.URL.Host)
	}
	stations, e := parseSelectedSource(contextReader{ctx, resp.Body}, now, &origin, selectStation)
	if e != nil {
		if !errors.Is(e, errInvalidGuideResponse) {
			e = errors.Join(errGuideParse, e)
		}
		if windowed && ctx.Err() == nil {
			e = errors.Join(errInvalidGuideResponse, e)
		}
	}
	return stations, origin, e
}

// Some panels reject the window parameters or produce a guide over the parser limits.
// Access denials, provider cooldowns, and cancellation keep their normal handling.
func retryDefaultXMLTV(err error) bool {
	var limit xmltvLimit
	var status guideHTTPStatus
	if errors.As(err, &status) {
		return status == 400 || status == 404 || status == 405 || status == 413 || status == 422
	}
	return errors.As(err, &limit) || errors.Is(err, errInvalidGuideResponse) || errors.Is(err, context.DeadlineExceeded)
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.reader.Read(p)
}

type inventory map[string]map[string]Candidate

type originKey struct{ channel, origin string }
type refreshRun struct {
	bulkNeed            int64
	busyNeed            int64
	stationPending      bool
	force               bool
	reused              int
	receivedBytes       int64
	in                  inputs
	choices             map[string]map[string]Candidate
	list                inventory
	perOrigin           map[originKey][]string
	ambiguous           map[originKey]bool
	index               int
	now                 int64
	savedAt             time.Time
	scheduledShort      bool
	stationRequests     int
	scheduledAlternates bool
	successes, failures int
	failureClasses      map[string]int
	deferred            bool
	backlog             bool
	cooldown            map[string]bool
	refused             map[int64]bool
	origins             map[string]string
}

const noGuideReason = "No verified source advertises a usable guide. Add an XMLTV feed or a source with guide data."

var errNoReadableGuide = errors.New("no guide source could be read")

type guideDeferred string

func (err guideDeferred) Error() string    { return string(err) }
func (guideDeferred) TemporaryCheck() bool { return true }

const errGuideChanged guideDeferred = "The source changed before its guide request. A fresh check is queued."
const errGuideBusy guideDeferred = "Guide deferred while the source is busy."
const errGuideBackoff guideDeferred = "Guide is waiting to retry a failed feed."
const errGuideBacklog guideDeferred = "Guide deferred by the transfer budget."

func (s *Service) Refresh(parent context.Context) error { return s.refresh(parent, true) }

func (s *Service) refresh(parent context.Context, force bool) (result error) {
	s.mu.Lock()
	if s.disabled {
		s.mu.Unlock()
		return ErrGuidesDisabled
	}
	if s.networkDone != nil {
		s.mu.Unlock()
		return errors.New("guide refresh already running")
	}
	force = force || s.refreshRequested
	s.refreshRequested = false
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	s.retryNeeded = false
	networkDone := make(chan struct{})
	s.networkDone = networkDone
	run := s.resume
	generation := s.generation
	s.resume = nil
	s.mu.Unlock()
	defer func() {
		if parent.Err() == nil {
			s.logRefresh(run, result, time.Now())
		}
	}()
	var retryAt time.Time
	var finished sync.Once
	releaseNetwork := func() { finished.Do(func() { close(networkDone) }) }
	defer func() {
		releaseNetwork()
		s.mu.Lock()
		cancel()

		s.cancel = nil
		s.retryAt = retryAt
		s.networkDone = nil
		s.mu.Unlock()
	}()
	if run != nil {
		run.receivedBytes = 0
		run.force = force
	}
	if run == nil || time.Since(run.savedAt) > 15*time.Minute || time.Since(time.Unix(run.now, 0)) > 2*time.Hour {
		in, err := s.inputs(ctx)
		if err != nil {
			if parent.Err() == nil && ctx.Err() != nil {
				s.Trigger()
			}
			return err
		}
		now := time.Now()
		run = &refreshRun{in: in, now: now.Unix(), force: force,
			cooldown: map[string]bool{}, refused: map[int64]bool{}, origins: map[string]string{},
			choices: map[string]map[string]Candidate{}, list: inventory{},
			perOrigin: map[originKey][]string{}, ambiguous: map[originKey]bool{}}
		run.prioritiseBulk(s.bulk.history)
	}
	lastCheckpoint := time.Now()
	for ctx.Err() == nil {
		if run.index > 0 && time.Since(lastCheckpoint) >= time.Minute {
			if err := s.publish(ctx, run, time.Now().Unix()); err != nil && ctx.Err() == nil {
				return err
			}
			lastCheckpoint = time.Now()
		}
		if run.index == len(run.in.jobs) {
			if !run.scheduledAlternates {
				run.scheduledAlternates = true
				if err := s.addAlternateFeeds(run); err != nil {
					return err
				}
				continue
			}
			if run.scheduledShort {
				break
			}
			s.addShortJobs(run)
			if len(run.in.jobs) > run.index && run.successes > 0 {
				// Publish the bulk XMLTV schedule before waiting for individual
				// subscriptions to fill the remaining gaps.
				if err := s.publish(ctx, run, time.Now().Unix()); err != nil && ctx.Err() == nil {
					return err
				}
			}
			run.scheduledShort = true
			continue
		}
		j := run.in.jobs[run.index]
		var stations map[string]*station
		var origin string
		var reused bool
		var err error
		switch {
		case run.cooldown[j.budgetProvider]:
			err = guideHTTPStatus(http.StatusTooManyRequests)
		case j.short != nil && run.refused[j.account]:
			err = guideHTTPStatus(http.StatusForbidden)
		case j.short == nil:
			stations, origin, reused, err = s.readBulk(ctx, run, j)
		default:
			stations, origin, err = s.download(ctx, run, j, run.accountStations(j))
		}
		if ctx.Err() != nil {
			break
		}
		run.index++
		if err != nil {
			if status := ingest.FailureStatus(err); status != 0 {
				err = guideHTTPStatus(status)
			} else if ingest.FailureKind(err) == "provider_pacing" {
				err = errGuideBusy
			}
		}
		if errors.Is(err, errGuideBackoff) {
			continue
		}
		if errors.Is(err, errGuideBacklog) {
			run.backlog = true
			if j.short != nil {
				run.stationPending = true
			}
			continue
		}
		if j.short == nil && (errors.Is(err, errGuideBusy) || errors.Is(err, errGuideChanged)) {
			need := s.bulk.estimate(bulkIdentity(j))
			if run.busyNeed == 0 || need < run.busyNeed {
				run.busyNeed = need
			}
		}
		if j.alternate {
			// A package that never fitted the budget keeps its place in the rotation.
			s.alternateSequence++
			s.alternateAttempts[j.account] = s.alternateSequence
		}
		if reused {
			run.reused++
		} else {
			run.recordAttempt(j, err)
		}
		run.considerExtended(j, stations, err)
		if err != nil {
			var status guideHTTPStatus
			if errors.As(err, &status) {
				if status == http.StatusTooManyRequests && j.budgetProvider != "" {
					run.cooldown[j.budgetProvider] = true
				}
				if j.short != nil && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
					run.refused[j.account] = true
				}
			}
			continue
		}
		if j.short == nil && j.budgetProvider != "" && len(stations) > 0 {
			if prior := run.origins[j.budgetProvider]; j.alternate && prior != "" {
				origin = prior // Additional accounts at this provider cannot cast extra votes.
			} else {
				run.origins[j.budgetProvider] = origin
			}
		}
		run.collect(j, stations, origin, !reused)
	}
	releaseNetwork()
	if parent.Err() != nil {
		return parent.Err()
	}
	if ctx.Err() != nil {
		s.mu.Lock()
		if generation == s.generation {
			run.savedAt = time.Now()
			s.resume = run
		}
		s.mu.Unlock()
		s.Trigger()
	}
	if err := s.publish(parent, run, time.Now().Unix()); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	retryAt = s.budgetRetry(run, time.Now())
	s.mu.Lock()
	s.retryNeeded = !s.disabled && (run.deferred || run.backlog)
	s.mu.Unlock()
	if run.failures > 0 && run.successes == 0 && run.reused == 0 {
		return errNoReadableGuide
	}
	return nil
}

// The parser can discard programme bodies for unrelated stations before
// retaining them. collect still checks uniqueness, station identity, and market.
func (run *refreshRun) accountStations(j *job) stationSelector {
	if j.short != nil || j.owner == nil || len(j.profiles) != 0 {
		return nil
	}
	return func(origin string, st *station) bool {
		if len(j.ids[st.id]) != 0 {
			return true
		}
		for _, label := range append([]string{st.id}, st.names...) {
			key := norm(label)
			if len(j.names[key]) != 0 {
				return true
			}
			for p := range j.scope {
				if len(run.in.labels[p][key]) != 0 || len(run.in.stationTargets(j.budgetProvider, p, key, st)) != 0 {
					return true
				}
			}
		}
		if len(run.in.displayTargets(j, st)) > 0 {
			return true
		}
		if len(run.in.pins) != 0 {
			for _, source := range []string{origin, run.origins[j.budgetProvider]} {
				if len(run.in.pins[stationID(source, st.id)]) != 0 {
					return true
				}
			}
		}
		return false
	}
}

func (run *refreshRun) collect(j *job, stations map[string]*station, origin string, fresh bool) {
	in, choices, list := run.in, run.choices, run.list
	perOrigin, ambiguous := run.perOrigin, run.ambiguous
	now := run.now
	// A failed external refresh retains its searchable inventory. A successful
	// replacement updates all rows in the same transaction as its schedule.
	for p := range j.profiles {
		list[p] = map[string]Candidate{}
	}
	// Cross-roster matches require a station label unique both within the
	// supplied guide and within this enabled tuner's channel list.
	named := map[string]string{} // channel to unique guide station
	unique := map[string]string{}
	if j.short == nil && len(j.scope) > 0 {
		for id, st := range stations {
			for _, ch := range in.displayTargets(j, st) {
				if previous, ok := named[ch]; ok && previous != id {
					named[ch] = ""
				} else if !ok {
					named[ch] = id
				}
			}
			for _, label := range append([]string{id}, st.names...) {
				key := norm(label)
				if previous, ok := unique[key]; ok && previous != id {
					unique[key] = ""
				} else if !ok {
					unique[key] = id
				}
			}
		}
	}
	namesByStation := map[string][]string{}
	for ch, id := range named {
		if id != "" {
			namesByStation[id] = append(namesByStation[id], ch)
		}
	}
	for id, st := range stations {
		sid := stationID(origin, id)
		n, next := nowNext(st.programmes, now)
		candidate := Candidate{ID: sid, Source: origin, Station: id, Name: st.displayName(), Now: n, Next: next, programmes: st.programmes}
		targets := map[string]bool{}
		for _, ch := range namesByStation[id] {
			targets[ch] = true
		}
		for c := range j.ids[id] {
			targets[c] = true
		}
		for p := range j.profiles {
			sample := candidate
			sample.programmes = nil
			list[p][sid] = sample
			for _, name := range append([]string{id}, st.names...) {
				for _, c := range in.labels[p][norm(name)] {
					targets[c] = true
				}
			}
		}
		// A pin carries its station through account/roster changes and may select
		// any station in the user's external XMLTV feed.
		for _, name := range append([]string{id}, st.names...) {
			for ch := range j.names[norm(name)] {
				targets[ch] = true
			}
		}
		for profile := range j.scope {
			for _, label := range append([]string{id}, st.names...) {
				key := norm(label)
				if unique[key] != id {
					continue
				}
				ids := in.labels[profile][key]
				if len(ids) == 1 && catalog.CrossRosterGuide(in.channels[ids[0]].ch, id, st.displayName()) {
					targets[ids[0]] = true
				}
				if key == norm(id) {
					ids = in.stationTargets(j.budgetProvider, profile, key, st)
					if len(ids) == 1 && catalog.CrossRosterGuide(in.channels[ids[0]].ch, id, st.displayName()) {
						targets[ids[0]] = true
					}
				}
			}
		}
		for _, ch := range in.pins[sid] {
			if j.profiles[in.channels[ch].ch.ProfileID] || j.scope[in.channels[ch].ch.ProfileID] || j.ids[id][ch] {
				targets[ch] = true
			}
		}
		for ch := range targets {
			c := in.channels[ch]
			if c == nil || (c.pin != sid && !catalog.GuideAllowed(c.ch, id, candidate.Name)) {
				continue
			}
			candidate.logo = st.logo
			if choices[ch] == nil {
				choices[ch] = map[string]Candidate{}
			}
			c.attempted = true
			if st.skippedNotice && len(st.programmes) == 0 {
				c.reason = noticeReason
				c.noteIssue(origin, noticeReason)
			}
			if len(st.programmes) > 0 {
				c.matched = true
				c.freshMatch = c.freshMatch || fresh
			}
			if old, seen := choices[ch][sid]; seen {
				if j.short != nil || j.alternate {
					choices[ch][sid] = extendStation(old, candidate, now)
				}
				continue
			}
			key := originKey{ch, origin}
			if !ambiguous[key] {
				group := perOrigin[key]
				if len(group) < 8 {
					perOrigin[key] = append(group, sid)
				} else {
					ambiguous[key] = true
					for _, other := range group {
						if other != c.pin {
							delete(choices[ch], other)
						}
					}
					delete(perOrigin, key)
				}
			}
			if !ambiguous[key] || c.pin == sid {
				choices[ch][sid] = candidate
			}
		}
	}
}

func (s *Service) publish(ctx context.Context, run *refreshRun, now int64) error {
	in, choices, list := run.in, run.choices, run.list
	// Calculate and serialise consensus outside the SQLite write transaction.
	// Publishing below then swaps the entire completed generation atomically.
	updated := map[string][]byte{}
	clearLogo := map[string]bool{}
	for id, c := range in.channels {
		if err := ctx.Err(); err != nil {
			return err
		}
		candidates := make([]Candidate, 0, len(choices[id]))
		for _, v := range choices[id] {
			candidates = append(candidates, v)
		}
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })
		resolved, conflict := run.resolveSchedule(ctx, candidates, c, now)

		record := c.old
		if !c.attempted && (c.available || in.feeds[c.ch.ProfileID] != "") {
			continue
		}
		// A failed feed is not evidence that the station lost its artwork.
		if len(candidates) != 0 || c.reason == "" {
			record.Logo = chooseLogo(candidates, c)
		}
		// A confirmed removal or station change retires the old image. A
		// failed guide or a rotating URL for the same station can keep it.
		if old := c.old.Logo; old != nil && (record.Logo == nil || record.Logo.Station != old.Station) {
			clearLogo[id] = true
		}
		record.Checked = now
		record.Schedule = resolved
		record.Conflict = conflict
		for _, listing := range resolved {
			if c.freshMatch && listing.State != "cached" {
				record.LastSuccess = now
				break
			}
		}
		if len(candidates) > 0 || (len(resolved) == 0 && c.reason == "") {
			record.Candidates = candidates
		}
		record.SourceIssues = c.issues
		record.Reason = c.reason
		if c.matched {
			record.Reason = ""
		}
		if !c.attempted {
			record.Reason = noGuideReason
		} else if record.Reason == "" && !c.matched {
			record.Reason = "No matching station supplied current or upcoming listings."
		}
		data, err := json.Marshal(record)
		if err != nil {
			return err
		}
		updated[id] = data
	}
	tx, e := s.store.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	valid := map[string]bool{}
	for _, c := range in.channels {
		p := c.ch.ProfileID
		if _, ok := valid[p]; !ok {
			var current string
			err := tx.QueryRowContext(ctx, "SELECT url FROM guide_feeds WHERE profile_id=?", p).Scan(&current)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			valid[p] = current == in.feeds[p]
		}
	}
	for id, data := range updated {
		c := in.channels[id]
		if !valid[c.ch.ProfileID] {
			continue
		}
		// The network refresh runs outside this transaction. A station edit,
		// disable, or pin correction during the fetch invalidates its result.
		aliases, _ := json.Marshal(c.ch.Aliases)
		written, err := tx.ExecContext(ctx, `INSERT INTO guide_channels(channel_id,pin,snapshot)
    SELECT c.id,?,? FROM active_channels c JOIN output_profiles p ON p.id=c.profile_id WHERE c.id=? AND c.profile_id=? AND c.enabled=1 AND coalesce(json_extract(p.extensions,'$.guides_disabled'),0)=0
    AND lower(c.region)=lower(?) AND c.name=? AND c.aliases=?
    AND coalesce((SELECT value FROM settings WHERE name='channel_station:'||c.id),'')=?
    ON CONFLICT(channel_id) DO UPDATE SET snapshot=excluded.snapshot WHERE guide_channels.pin=excluded.pin`,
			c.pin, string(data), id, c.ch.ProfileID, c.ch.Region, c.ch.Name, string(aliases), c.ch.Station)
		if err != nil {
			return err
		}
		if clearLogo[id] {
			n, err := written.RowsAffected()
			if err != nil {
				return err
			}
			if n > 0 {
				if _, err := tx.ExecContext(ctx, `DELETE FROM channel_logos WHERE channel_id=? AND custom=0 AND source LIKE 'guide:%'`, id); err != nil {
					return err
				}
			}
		}
	}
	for profile, stations := range list {
		if !valid[profile] {
			continue
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM guide_stations WHERE profile_id=?", profile); e != nil {
			return e
		}
		for id, v := range stations {
			data, err := json.Marshal(v)
			if err != nil {
				return err
			}
			if _, e = tx.ExecContext(ctx, `INSERT INTO guide_stations(profile_id,id,station,name,sample) SELECT id,?,?,?,? FROM output_profiles WHERE id=? AND coalesce(json_extract(extensions,'$.guides_disabled'),0)=0`, id, v.Station, v.Name, string(data), profile); e != nil {
				return e
			}
		}
	}
	return tx.Commit()
}

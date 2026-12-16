package autofeed

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type candidate struct {
	url     string
	created time.Time
}

type findCandidate func(context.Context, string, string, time.Time, func(string) (bool, error)) (candidate, error)

type feedError struct {
	message string
	retry   time.Duration
	auth    bool
}

func (e *feedError) Error() string { return e.message }

type redlisten struct {
	client *http.Client
	base   string
}

func newRedlisten() redlisten {
	return redlisten{
		client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		base: "https://api.redlisten.com",
	}
}

type redditPost struct {
	Title    string  `json:"title"`
	Body     string  `json:"selftext"`
	URL      string  `json:"url"`
	External string  `json:"url_overridden_by_dest"`
	Created  float64 `json:"created_utc"`
	Self     bool    `json:"is_self"`
	Removed  bool    `json:"removed"`
	Deleted  bool    `json:"deleted"`
	Removal  string  `json:"removed_by_category"`
}

func (p redditPost) sourceURL() string {
	body := strings.TrimSpace(p.Body)
	switch {
	case p.Removed || p.Deleted || p.Removal != "":
		return ""
	case body != "":
		return singleURL(body)
	case p.Self:
		return singleURL(p.Title)
	default:
		value := p.External
		if value == "" {
			value = p.URL
		}
		source := singleURL(value)
		u, _ := url.Parse(source)
		if u == nil {
			return ""
		}
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if host == "reddit.com" || strings.HasSuffix(host, ".reddit.com") || host == "redd.it" || strings.HasSuffix(host, ".redd.it") {
			return ""
		}
		return source
	}
}

func singleURL(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 2<<20 || strings.ContainsFunc(value, unicode.IsSpace) {
		return ""
	}
	if strings.Contains(value, "://") {
		return httpURL(value)
	}
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		decoded, err := encoding.DecodeString(value)
		if err == nil {
			return httpURL(string(decoded))
		}
	}
	return ""
}

func httpURL(text string) string {
	if !utf8.ValidString(text) || strings.ContainsAny(text, "<>\"`") || strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return ""
	}
	u, err := url.Parse(text)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return ""
	}
	return text
}

type listing struct {
	Data *struct {
		After    string `json:"after"`
		Children []struct {
			Kind string     `json:"kind"`
			Data redditPost `json:"data"`
		} `json:"children"`
	} `json:"data"`
}

func (r redlisten) find(ctx context.Context, subreddit, key string, cutoff time.Time, used func(string) (bool, error)) (candidate, error) {
	var after string
	seen := make(map[string]bool)
	for {
		page, err := r.page(ctx, subreddit, key, after)
		if err != nil {
			return candidate{}, err
		}
		for _, post := range page.Data.Children {
			if post.Kind != "t3" || post.Data.Created <= 0 {
				continue
			}
			created := time.Unix(int64(post.Data.Created), 0)
			if created.Before(cutoff) {
				// Redlisten's /new listing is ordered from newest to oldest.
				return candidate{}, nil
			}
			source := post.Data.sourceURL()
			if source == "" {
				continue
			}
			exists, err := used(source)
			if err != nil {
				return candidate{}, err
			}
			if !exists {
				return candidate{url: source, created: created}, nil
			}
		}
		after = page.Data.After
		if after == "" {
			return candidate{}, nil
		}
		if seen[after] {
			return candidate{}, &feedError{message: "Redlisten returned a repeated page cursor."}
		}
		seen[after] = true
	}
}

func (r redlisten) page(ctx context.Context, subreddit, key, after string) (listing, error) {
	var page listing
	query := url.Values{"limit": {"50"}}
	if after != "" {
		query.Set("after", after)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+"/r/"+url.PathEscape(subreddit)+"/new?"+query.Encode(), nil)
	if err != nil {
		return page, &feedError{message: "Could not prepare the Redlisten request."}
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	res, err := r.client.Do(req)
	if err != nil {
		return page, &feedError{message: "Could not reach Redlisten."}
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		const maxPage = 8 << 20
		body, err := io.ReadAll(io.LimitReader(res.Body, maxPage+1))
		if err != nil || len(body) > maxPage || json.Unmarshal(body, &page) != nil || page.Data == nil || page.Data.Children == nil {
			return listing{}, &feedError{message: "Redlisten returned an unreadable listing."}
		}
		return page, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return page, &feedError{message: "Redlisten denied access. Check the API key and subreddit, then save the settings.", auth: true}
	case http.StatusNotFound:
		return page, &feedError{message: "Redlisten could not find this subreddit."}
	case http.StatusTooManyRequests:
		return page, &feedError{message: "Redlisten rate limit reached.", retry: max(time.Minute, retryAfter(res.Header.Get("Retry-After"), time.Now()))}
	default:
		return page, &feedError{message: "Redlisten returned HTTP " + strconv.Itoa(res.StatusCode) + ".", retry: retryAfter(res.Header.Get("Retry-After"), time.Now())}
	}
}

func retryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if until, err := http.ParseTime(value); err == nil {
		return max(0, until.Sub(now))
	}
	return 0
}

var errReceiptUnavailable = errors.New("Could not check the Autofeed import history.")

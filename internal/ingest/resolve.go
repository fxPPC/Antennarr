package ingest

import (
	"antennarr/internal/netguard"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// Resolver retrieves only explicitly submitted material, never scheduled discovery.
// Fragment keys stay local; they are never sent to paste.sh or redirect targets.
type Resolver struct{ Client *http.Client }
type ImportReport struct {
	Portals     []PortalAccount `json:"-"`
	Entries     []Entry         `json:"-"`
	Pages       int             `json:"pages"`
	Duplicates  int             `json:"duplicates"`
	FailedItems int             `json:"failed_items"`
	Warnings    []string        `json:"warnings"`
}

// ImportProblem messages are safe to show and log. Raw network errors can contain
// the complete submitted URL, including query credentials.
type ImportProblem string

func (p ImportProblem) Error() string { return string(p) }

var markdownLink = regexp.MustCompile(`\[[^\]]*\]\((https?://[^\s]+)\)`)

// ResolveLists accepts URLs (including encoded URLs) at the UI boundary. Flexible
// account and playlist parsing is reserved for the fetched list content.
func (r Resolver) ResolveLists(ctx context.Context, input string) (ImportReport, error) {
	if len(input) > 2<<20 {
		return ImportReport{}, ImportProblem("import exceeds 2 MiB")
	}
	decoded := DecodeLines(input)
	invalid := strings.Contains(decoded, "#EXTM3U") || len(urlToken.FindAllString(decoded, -1)) == 0
	for _, line := range strings.Split(decoded, "\n") {
		line = strings.TrimSpace(line)
		if labels.MatchString(line) && !strings.HasPrefix(line, "https://") && !strings.HasPrefix(line, "http://") && !strings.HasPrefix(line, "[") {
			invalid = true
		}
	}
	if invalid {
		return ImportReport{}, ImportProblem("enter list URLs or Base64-encoded URLs, one per line")
	}
	return r.resolve(ctx, input, false)
}

// ResolveProviderList retrieves the exact authorised revision URL. A provider
// list cannot delegate retrieval to other list URLs.
func (r Resolver) ResolveProviderList(ctx context.Context, input string) (ImportReport, error) {
	return r.resolve(ctx, input, true)
}

func (r Resolver) resolve(ctx context.Context, input string, exact bool) (ImportReport, error) {
	report := ImportReport{Warnings: []string{}}
	seenPages := map[string]bool{}
	seenEntries := map[string]bool{}
	portalIndexes := map[string]int{}
	addPortal := func(a PortalAccount) error {
		key := a.PortalURL + "\x00" + a.MAC
		if i, ok := portalIndexes[key]; ok {
			report.Duplicates++
			if report.Portals[i].NeedsPlaylist() || !a.NeedsPlaylist() {
				report.Portals[i] = a
			}
			return nil
		}
		if len(report.Portals)+len(report.Entries) >= 20000 {
			return ImportProblem("too many source records")
		}
		portalIndexes[key] = len(report.Portals)
		report.Portals = append(report.Portals, a)
		return nil
	}
	total := 0
	var walk func(string, int, *url.URL) error
	add := func(e Entry) error {
		if len(report.Portals)+len(report.Entries) >= 20000 {
			return ImportProblem("too many source records")
		}
		key := e.Kind + "\x00" + e.Endpoint + "\x00" + e.Username + "\x00" + e.Password + "\x00" + e.URL
		if seenEntries[key] {
			report.Duplicates++
			return nil
		}
		seenEntries[key] = true
		report.Entries = append(report.Entries, e)
		return nil
	}
	walk = func(text string, depth int, base *url.URL) error {
		if depth > 5 {
			return ImportProblem("nested source link limit reached")
		}
		if len(text) > 2<<20 {
			return ImportProblem("source material exceeds 2 MiB")
		}
		text = DecodeText(strings.TrimSpace(text))
		text = markdownLink.ReplaceAllString(text, "$1")
		if depth > 0 {
			remaining, accounts, invalid := splitPortalList(text)
			for _, account := range accounts {
				if err := addPortal(account); err != nil {
					return err
				}
			}
			if invalid > 0 {
				report.FailedItems += invalid
				report.Warnings = append(report.Warnings, fmt.Sprintf("Page %d contained %d incomplete or invalid portal records.", report.Pages, invalid))
			}
			text = remaining
			if strings.TrimSpace(text) == "" {
				return nil
			}
		}
		var guide string
		if base != nil {
			header, _, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(text, "\ufeff")), "\n")
			if fields := strings.Fields(header); len(fields) > 0 && fields[0] == "#EXTM3U" {
				guide = playlistGuide(base, header, false)
			}
		}
		var rows []Entry
		var err error
		if depth == 0 && exact {
			rows = []Entry{{URL: input}}
		} else if depth == 0 {
			rows = nil
			err = nil
			for _, raw := range urlToken.FindAllString(DecodeLines(text), -1) {
				raw = strings.TrimRight(raw, ")],;")
				if account, ok := issuedMACPlaylist(raw); ok {
					if normalisePortalSource(&account) != nil {
						report.FailedItems++
						report.Warnings = append(report.Warnings, "A MAC playlist URL is invalid.")
						continue
					}
					if err := addPortal(account); err != nil {
						return err
					}
					continue
				}
				canonical, e := Canonical(raw)
				if e != nil {
					return ImportProblem("Invalid list URL.")
				}
				rows = append(rows, Entry{Kind: "direct", URL: canonical, Name: "Unnamed stream"})
			}
		} else {
			rows, err = Parse([]byte(text))
		}
		if err != nil {
			return err
		}
		for _, entry := range rows {
			if depth > 0 && (entry.Kind == "xtream" || isMedia(entry.URL) || entry.Name != "Unnamed stream") {
				entry.GuideURL = guide
				if e := add(entry); e != nil {
					return e
				}
				continue
			}
			if exact && depth > 0 {
				report.FailedItems++
				continue
			}
			// Recover the fragment from the original supplied text, before Canonical strips it.
			raw := entry.URL
			for _, token := range urlToken.FindAllString(DecodeLines(text), -1) {
				if exact {
					break
				}
				token = strings.TrimRight(token, ")],;")
				base, _ := Canonical(token)
				if base == entry.URL {
					raw = token
					break
				}
			}
			candidateURL, _ := url.Parse(raw)
			if depth > 0 && candidateURL != nil && !pastePage(candidateURL) {
				ext := strings.ToLower(path.Ext(candidateURL.Path))
				if ext != ".txt" && ext != ".m3u" && ext != ".json" {
					continue
				}
			}
			if seenPages[raw] {
				continue
			}
			seenPages[raw] = true
			if report.Pages >= 12 {
				report.FailedItems++
				if len(report.Warnings) == 0 || report.Warnings[len(report.Warnings)-1] != "Source page limit reached; import further links separately." {
					report.Warnings = append(report.Warnings, "Source page limit reached; import further links separately.")
				}
				continue
			}
			report.Pages++
			u, e := url.Parse(raw)
			if e != nil {
				return ImportProblem("invalid source link")
			}
			fragment := u.Fragment
			u.Fragment = ""
			u.RawFragment = ""
			paste := !exact && strings.EqualFold(u.Hostname(), "paste.sh")
			id := strings.Trim(u.Path, "/")
			if !exact {
				rawPage(u)
			}
			if paste {
				if strings.Contains(id, "/") || !regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`).MatchString(id) {
					return ImportProblem("invalid paste.sh link")
				}
				u.Path = "/" + id + ".txt"
			}
			resp, e := netguard.Request(ctx, r.Client, "GET", u.String())
			if e != nil {
				report.FailedItems++
				message := "Connection failed or the destination was blocked."
				if errors.Is(e, context.DeadlineExceeded) {
					message = "The request timed out."
				}
				report.Warnings = append(report.Warnings, fmt.Sprintf("Page %d: %s", report.Pages, message))
				continue
			}
			if resp.StatusCode != http.StatusOK {
				report.FailedItems++
				resp.Body.Close()
				report.Warnings = append(report.Warnings, fmt.Sprintf("Page %d returned HTTP %d.", report.Pages, resp.StatusCode))
				continue
			}
			b, readErr := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
			resp.Body.Close()
			total += len(b)
			if total > 8<<20 {
				return ImportProblem("The batch exceeds the 8 MiB download limit.")
			}
			if readErr != nil || len(b) > 2<<20 {
				report.FailedItems++
				message := "The download was interrupted."
				if errors.Is(readErr, context.DeadlineExceeded) {
					message = "The download timed out."
				}
				if len(b) > 2<<20 {
					message = "The page exceeds the 2 MiB limit."
				}
				report.Warnings = append(report.Warnings, fmt.Sprintf("Page %d: %s", report.Pages, message))
				continue
			}
			if paste {
				b, e = decryptPaste(id, fragment, resp.Header.Get("Content-Type"), resp.Header.Get("ETag"), b)
				if e != nil {
					report.FailedItems++
					report.Warnings = append(report.Warnings, "A paste could not be decrypted: missing/wrong key, damaged data, or unsupported format.")
					continue
				}
			}
			body := pageText(b, resp.Header.Get("Content-Type"))
			finalURL := u
			if resp.Request != nil && resp.Request.URL != nil {
				finalURL = resp.Request.URL
			}
			walkErr := walk(body, depth+1, finalURL)
			if walkErr != nil && total > 8<<20 {
				return walkErr
			}
			if walkErr != nil {
				report.FailedItems++
				report.Warnings = append(report.Warnings, "A source page contained no complete accounts or used an unsupported format.")
			}
		}
		return nil
	}
	if len(input) > 2<<20 {
		return report, ImportProblem("import exceeds 2 MiB")
	}
	if err := walk(DecodeLines(input), 0, nil); err != nil {
		return report, err
	}
	if len(report.Entries)+len(report.Portals) == 0 {
		if len(report.Warnings) > 0 {
			return report, ImportProblem("No entries imported. " + strings.Join(report.Warnings, " "))
		}
		return report, ImportProblem("no complete sources found; check that pages are available and paste links include their full fragment key")
	}
	return report, nil
}
func DecodeLines(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, v := range lines {
		lines[i] = DecodeText(v)
	}
	return strings.Join(lines, "\n")
}
func isMedia(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil {
		return false
	}
	ext := strings.ToLower(path.Ext(u.Path))
	return ext == ".ts" || ext == ".m3u8" || strings.Contains(u.Path, "/live/") || u.Query().Get("type") == "m3u_plus"
}

// Package ingest's portal adapter reads operator-provisioned subscriber exports.
// The REST variant reads one registered subscription and intersects its channel
// IDs with the operator's export. No device identity is presented as a login.
package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"antennarr/internal/netguard"
)

type PortalAccount struct {
	PortalURL     string `json:"portal_url"`
	MAC           string `json:"mac"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	GuideURL      string `json:"guide_url,omitempty"`
	PlaylistGuide string `json:"playlist_guide,omitempty"`
	PlaylistURL   string `json:"playlist_url,omitempty"`
}

// XMLTV returns the operator override or the guide advertised by the playlist.
func (a PortalAccount) XMLTV() string {
	if a.GuideURL != "" {
		return a.GuideURL
	}
	return a.PlaylistGuide
}

func validGuide(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 8192 && u.Scheme == "https" && u.User == nil && netguard.URL(u) == nil
}

type PortalChannel struct {
	Key, Name, TVGID, Region, URL string
	LogoURL                       string `json:"-"`
}

func (a PortalAccount) NeedsPlaylist() bool {
	return a.PlaylistURL == "" && a.Username == "" && a.Password == ""
}

func (a *PortalAccount) Normalise() error {
	if err := a.NormaliseListRecord(); err != nil {
		return err
	}
	if a.NeedsPlaylist() {
		return errors.New("supply an account playlist URL or subscriber-scoped REST credentials")
	}
	return nil
}

// A list can identify a device before its subscriber export is supplied.
func (a *PortalAccount) NormaliseListRecord() error {
	mac, err := net.ParseMAC(strings.TrimSpace(a.MAC))
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || bytes.Equal(mac, make([]byte, 6)) {
		return errors.New("enter the registered six-byte unicast MAC address")
	}
	a.MAC = strings.ToUpper(mac.String())
	a.PortalURL = strings.TrimSpace(a.PortalURL)
	a.PlaylistURL = strings.TrimSpace(a.PlaylistURL)
	a.GuideURL = strings.TrimSpace(a.GuideURL)
	if a.GuideURL != "" && !validGuide(a.GuideURL) {
		return errors.New("enter a public HTTPS XMLTV URL")
	}
	u, err := url.Parse(a.PortalURL)
	// The portal base is only an identifier in playlist mode. All upstream
	// requests carrying account data still require HTTPS.
	if err != nil || (u.Scheme != "https" && (u.Scheme != "http" || a.Username != "" || a.Password != "")) || len(a.PortalURL) > 2048 || u.User != nil || u.RawQuery != "" || netguard.URL(u) != nil {
		return errors.New("enter the public HTTPS portal base URL")
	}
	raw, _ := Canonical(a.PortalURL)
	// Operators also give subscribers the standard middleware web client URL.
	a.PortalURL = strings.TrimSuffix(strings.TrimRight(raw, "/"), "/c")
	if (a.Username == "") != (a.Password == "") || strings.Contains(a.Username, ":") || len(a.Username) > 256 || len(a.Password) > 2048 {
		return errors.New("enter both subscriber credentials or leave both blank")
	}
	if a.PlaylistURL != "" {
		p, err := url.Parse(a.PlaylistURL)
		if err != nil || len(a.PlaylistURL) > 8192 || p.Scheme != "https" || p.User != nil || netguard.URL(p) != nil {
			return errors.New("enter the operator-issued public HTTPS account playlist URL")
		}
		if strings.HasSuffix(strings.TrimRight(p.Path, "/"), "/server/tools/m3u.php") {
			return errors.New("use subscriber REST credentials for the portal-wide export")
		}
		if a.Username != "" && !sameSubscriberOrigin(u, p) {
			return errors.New("subscriber credentials may only be sent to the configured portal host")
		}
	}
	return nil
}

// HTTPS with an explicit default port is the same subscriber origin. Other
// port numbers, schemes, and hosts require their own explicit authorisation.
func sameSubscriberOrigin(a, b *url.URL) bool {
	if a == nil || b == nil || a.Scheme != "https" || b.Scheme != "https" || !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	port := func(u *url.URL) string {
		if u.Port() == "" {
			return "443"
		}
		return u.Port()
	}
	return port(a) == port(b)
}

func (a PortalAccount) read(ctx context.Context, client *http.Client, endpoint string) ([]byte, *url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || netguard.URL(u) != nil {
		return nil, nil, errors.New("invalid portal destination")
	}
	portal, err := url.Parse(a.PortalURL)
	if err != nil || (!sameSubscriberOrigin(portal, u) && (a.Username != "" || endpoint != a.PlaylistURL)) {
		return nil, nil, errors.New("destination outside the subscriber account")
	}
	headers := make(http.Header)
	headers.Set("User-Agent", "Antennarr (subscriber playlist client)")
	if a.Username != "" {
		auth := base64.StdEncoding.EncodeToString([]byte(a.Username + ":" + a.Password))
		headers.Set("Authorization", "Basic "+auth)
	}
	// Keep the guarded, moderated transport from the caller. A default
	// client would otherwise consult system proxies and resolve at dial time.
	httpClient := *client
	if httpClient.Transport == nil || httpClient.Transport == http.DefaultTransport {
		httpClient.Transport = netguard.Client(client.Timeout).Transport
	}
	original := client.CheckRedirect
	finalURL := u
	httpClient.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 3 || !sameSubscriberOrigin(u, r.URL) || r.URL.User != nil || netguard.URL(r.URL) != nil {
			return errors.New("portal redirected outside its configured origin")
		}
		r.Header.Del("Referer")
		if original != nil {
			if err := original(r, via); err != nil {
				return err
			}
		}
		finalURL = r.URL
		return nil
	}
	resp, err := netguard.RequestWithHeaders(ctx, &httpClient, http.MethodGet, endpoint, headers)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, nil, errors.New("portal denied access to this subscription")
	}
	if resp.StatusCode != 200 {
		return nil, nil, errors.New("portal did not return the requested subscriber data")
	}
	const limit = 2 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) > limit {
		return nil, nil, errors.New("portal response incomplete or larger than 2 MiB")
	}
	return b, finalURL, nil
}

type portalDevice struct {
	MAC      string        `json:"mac"`
	Status   json.Number   `json:"status"`
	Channels []json.Number `json:"sub_ch"`
}
type portalStation struct {
	ID     json.Number `json:"id"`
	Name   string      `json:"name"`
	Number json.Number `json:"number"`
}

func portalRows[T any](ctx context.Context, client *http.Client, a PortalAccount, resource string) ([]T, error) {
	b, _, err := a.read(ctx, client, a.PortalURL+"/api/"+resource)
	if err != nil {
		return nil, err
	}
	var result struct {
		Status  string
		Results []T
	}
	if json.Unmarshal(b, &result) != nil || result.Status != "OK" || result.Results == nil || len(result.Results) > 20000 {
		return nil, errors.New("invalid subscriber API response")
	}
	return result.Results, nil
}

func (a PortalAccount) subscribedStations(ctx context.Context, client *http.Client) (map[string]string, error) {
	stb, err := portalRows[portalDevice](ctx, client, a, "stb/"+a.MAC)
	if err != nil {
		return nil, err
	}
	if len(stb) != 1 || !strings.EqualFold(stb[0].MAC, a.MAC) || stb[0].Status.String() != "1" {
		return nil, errors.New("registered device is unavailable or inactive")
	}
	sub, err := portalRows[portalDevice](ctx, client, a, "itv_subscription/"+a.MAC)
	if err != nil {
		return nil, err
	}
	if len(sub) != 1 || !strings.EqualFold(sub[0].MAC, a.MAC) || sub[0].Channels == nil {
		return nil, errors.New("subscription does not identify the registered device")
	}
	entitled := map[string]bool{}
	for _, id := range sub[0].Channels {
		entitled[id.String()] = true
	}
	stations, err := portalRows[portalStation](ctx, client, a, "itv")
	if err != nil {
		return nil, err
	}
	// Include ambiguous labels in this check even when only one ID is entitled.
	labels := map[string]string{}
	for _, s := range stations {
		display := s.Number.String() + ". " + strings.TrimSpace(s.Name)
		if previous, found := labels[display]; (found && previous != s.ID.String()) || !entitled[s.ID.String()] || s.ID == "" || s.Name == "" {
			labels[display] = ""
		} else {
			labels[display] = s.ID.String()
		}
	}
	return labels, nil
}

// Relative links in an operator export use the final playlist location.
// ResolveReference discards its signed query when a new path is supplied.
func exportReference(base *url.URL, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 {
		return nil, errors.New("invalid export URL")
	}
	if !u.IsAbs() {
		if (u.Path == "" && u.Host == "") || strings.ContainsAny(raw, " \t") {
			return nil, errors.New("invalid relative URL in portal export")
		}
		u = base.ResolveReference(u)
	}
	if (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() == "" {
		return nil, errors.New("missing host in portal export")
	}
	return u, nil
}

func (a *PortalAccount) Channels(ctx context.Context, client *http.Client) ([]PortalChannel, error) {
	if err := a.Normalise(); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("portal client unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var entitled map[string]string
	export := a.PlaylistURL
	if export == "" {
		var err error
		entitled, err = a.subscribedStations(ctx, client)
		if err != nil {
			return nil, err
		}
		export = a.PortalURL + "/server/tools/m3u.php"
	}
	b, base, err := a.read(ctx, client, export)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(strings.TrimPrefix(string(b), "\ufeff")), "\n")
	if fields := strings.Fields(lines[0]); len(fields) == 0 || fields[0] != "#EXTM3U" {
		return nil, errors.New("portal export is not an extended M3U playlist")
	}
	advertisedGuide := playlistGuide(base, lines[0], true)
	var out []PortalChannel
	seen := map[string]int{}
	ambiguous := map[string]bool{}
	countries := map[string]string{}
	name, tvg, logo, country := "", "", "", ""
	described, usable := false, false
	for _, s := range lines[1:] {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "#EXT-X-") {
			return nil, errors.New("use a channel catalogue rather than an HLS stream")
		}
		if strings.HasPrefix(s, "#EXTINF:") {
			if name != "" {
				return nil, errors.New("portal export contains a channel without a playback URL")
			}
			described = true
			attrs, label := playlistDescription(s)
			name = label
			if name == "" || len(name) > 512 {
				return nil, errors.New("invalid channel description in portal export")
			}
			tvg, _, logo, country = playlistAttributes(attrs)
			continue
		}
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		described = true
		station, id, icon, region := name, tvg, logo, country
		name, tvg, logo, country = "", "", "", ""
		if station == "" || len(id) > 256 {
			return nil, errors.New("incomplete channel description in portal export")
		}
		u, err := exportReference(base, s)
		if err != nil {
			return nil, errors.New("invalid playback URL in portal export")
		}
		if u.User != nil || netguard.URL(u) != nil {
			continue
		}
		usable = true
		key := "playlist\x00" + station + "\x00" + id
		if entitled != nil {
			channelID := entitled[station]
			if channelID == "" {
				continue
			}
			key = "station\x00" + channelID
			_, station, _ = strings.Cut(station, ". ")
		} else if region != "" {
			// Same-name stations can coexist across markets. Legacy exports
			// without a country retain their original reference.
			key += "\x00" + region
		}
		h := sha256.Sum256([]byte(key))
		key = hex.EncodeToString(h[:])
		channel := PortalChannel{Key: key, Name: station, TVGID: id, Region: region, URL: u.String(), LogoURL: icon}
		if region != "" {
			countries[channel.URL] = mergePlaylistCountry(countries[channel.URL], region)
		}
		if previous, exists := seen[key]; exists {
			// Artwork may vary between otherwise identical exports. It must
			// never change station identity or make playback ambiguous.
			prev := &out[previous]
			if prev.Name != station || prev.TVGID != id || prev.Region != region || prev.URL != channel.URL {
				ambiguous[key] = true
			} else if prev.LogoURL == "" {
				prev.LogoURL = icon
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, channel)
		if len(out) > 20000 {
			return nil, errors.New("portal channel limit exceeded")
		}
	}
	if name != "" {
		return nil, errors.New("portal export ended before the last playback URL")
	}
	if described && !usable {
		return nil, errors.New("no usable HTTP channels in portal response")
	}
	filtered := out[:0]
	for _, c := range out {
		if ambiguous[c.Key] || (countries[c.URL] == AmbiguousCountry && c.Region != AmbiguousCountry) {
			continue
		}
		filtered = append(filtered, c)
	}
	a.PlaylistGuide = advertisedGuide
	return filtered, nil
}

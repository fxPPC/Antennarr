package ingest

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

const macText = "(?:[a-f0-9]{2}[:-]){5}[a-f0-9]{2}"

var macRecord = regexp.MustCompile("(?i)" + macText)
var portalFields = regexp.MustCompile("(?i)(?:^|[ \\t│┃•─])(portal(?:[ _]url)?|server(?:[ _]url)?|host|url|mac(?:[ _]address)?|playlist(?:[ _]url)?|m3u(?:[ _]url)?|xmltv(?:[ _]url)?|guide[ _]url|username|password)\\s*[:=➤→]\\s*")
var portalTable = regexp.MustCompile("(?i)^\\s*(https?://[^\\s|]+)\\s*(?:\\||\\s)\\s*(" + macText + ")(?:(?:\\s*\\|\\s*|\\s+)(https?://[^\\s|]+))?\\s*$")

// An operator-issued playlist can identify the device in its own URL.
// Keep the original signed URL intact. Derive only the portal base locally.
func issuedMACPlaylist(raw string) (PortalAccount, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.RawQuery == "" || u.User != nil {
		return PortalAccount{}, false
	}
	path := strings.ToLower(u.Path)
	if !strings.HasSuffix(path, ".m3u") && !strings.HasSuffix(path, "/get.php") {
		return PortalAccount{}, false
	}
	mac := u.Query().Get("mac")
	if mac == "" {
		return PortalAccount{}, false
	}
	return PortalAccount{MAC: mac, PlaylistURL: raw}, true
}

func setPortalField(a *PortalAccount, key, value string) {
	key = strings.ToLower(strings.NewReplacer(" ", "", "_", "").Replace(key))
	switch key {
	case "server", "serverurl", "host", "url", "portal", "portalurl":
		a.PortalURL = value
	case "mac", "macaddress":
		a.MAC = value
	case "playlist", "playlisturl", "m3u", "m3uurl":
		a.PlaylistURL = value
	case "xmltv", "xmltvurl", "guideurl":
		a.GuideURL = value
	case "username":
		a.Username = value
	case "password":
		a.Password = value
	}
}

// A playlist is sufficient to identify its publishing origin, even when the
// provider omitted a separate middleware base. Do not rebuild the signed URL.
func normalisePortalSource(a *PortalAccount) error {
	if a.PlaylistURL == "" {
		u, err := url.Parse(a.PortalURL)
		if err == nil && (u.RawQuery != "" || strings.HasSuffix(strings.ToLower(u.Path), ".m3u")) {
			a.PlaylistURL, a.PortalURL = a.PortalURL, ""
		}
	}
	if a.PortalURL == "" && a.PlaylistURL != "" {
		u, err := url.Parse(a.PlaylistURL)
		if err == nil {
			u.Path = u.Path[:strings.LastIndex(u.Path, "/")+1]
			u.RawPath, u.RawQuery, u.Fragment = "", "", ""
			a.PortalURL = u.String()
		}
	}
	return a.NormaliseListRecord()
}

// Extract only complete portal blocks, leaving other records for the existing
// playlist and Xtream parsers. Malformed device blocks never become stream URLs.
func splitPortalList(text string) (string, []PortalAccount, int) {
	if strings.HasPrefix(strings.TrimSpace(text), "#EXTM3U") {
		return text, nil, 0
	}
	decoded := DecodeLines(text)
	if !macRecord.MatchString(decoded) && !strings.Contains(strings.ToLower(decoded), "mac") {
		return text, nil, 0
	}
	var accounts []PortalAccount
	invalid := 0
	add := func(a PortalAccount) {
		if normalisePortalSource(&a) != nil {
			invalid++
			return
		}
		accounts = append(accounts, a)
	}
	var obj any
	if json.Unmarshal([]byte(decoded), &obj) == nil {
		var filter func(any) any
		filter = func(value any) any {
			switch v := value.(type) {
			case []any:
				remaining := make([]any, 0, len(v))
				for _, item := range v {
					if kept := filter(item); kept != nil {
						remaining = append(remaining, kept)
					}
				}
				if len(remaining) == 0 {
					return nil
				}
				return remaining
			case map[string]any:
				var a PortalAccount
				hasMAC := false
				var genericURL string
				for key, val := range v {
					k := strings.ToLower(key)
					if k == "mac" || k == "mac_address" || k == "mac address" {
						hasMAC = true
					}
					if field, ok := val.(string); ok {
						if k == "url" {
							genericURL = field
						} else {
							setPortalField(&a, key, field)
						}
					}
				}
				if hasMAC {
					if a.PortalURL == "" {
						a.PortalURL = genericURL
					} else if a.PlaylistURL == "" {
						a.PlaylistURL = genericURL
					}
					add(a)
					return nil
				}
				for key, item := range v {
					switch item.(type) {
					case []any, map[string]any:
						if kept := filter(item); kept != nil {
							v[key] = kept
						} else {
							delete(v, key)
						}
					}
				}
				if len(v) == 0 {
					return nil
				}
			}
			return value
		}
		remaining := filter(obj)
		if len(accounts)+invalid > 0 {
			if remaining == nil {
				return "", accounts, invalid
			}
			b, _ := json.Marshal(remaining)
			return string(b), accounts, invalid
		}
		return text, nil, 0
	}
	var remainder, block []string
	var account PortalAccount
	flush := func() {
		if account.MAC != "" {
			add(account)
		} else {
			remainder = append(remainder, block...)
		}
		block = nil
		account = PortalAccount{}
	}
	for _, raw := range strings.Split(decoded, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if m := portalTable.FindStringSubmatch(line); m != nil {
			flush()
			add(PortalAccount{PortalURL: m[1], MAC: m[2], PlaylistURL: m[3]})
			continue
		}
		if strings.HasPrefix(line, "https://") || strings.HasPrefix(line, "http://") {
			flush()
			if a, ok := issuedMACPlaylist(line); ok {
				add(a)
				continue
			}
			block = append(block, raw)
			account.PortalURL = line
			continue
		}
		fields := portalFields.FindAllStringSubmatchIndex(line, -1)
		if len(fields) == 0 {
			if macRecord.FindString(line) == line {
				if account.MAC != "" {
					server := account.PortalURL
					flush()
					account.PortalURL = server
				}
				account.MAC = line
				block = append(block, raw)
				continue
			}
			flush()
			remainder = append(remainder, raw)
			continue
		}
		for i, m := range fields {
			key := line[m[2]:m[3]]
			end := len(line)
			if i+1 < len(fields) {
				end = fields[i+1][0]
			}
			value := strings.Trim(line[m[1]:end], " \t│┃|")
			var next PortalAccount
			setPortalField(&next, key, value)
			if next.PortalURL != "" && account.PortalURL != "" {
				flush()
			}
			if next.MAC != "" && account.MAC != "" {
				server := account.PortalURL
				flush()
				account.PortalURL = server
			}
			setPortalField(&account, key, value)
		}
		block = append(block, raw)
	}
	flush()
	if len(accounts)+invalid == 0 {
		return text, nil, 0
	}
	return strings.Join(remainder, "\n"), accounts, invalid
}

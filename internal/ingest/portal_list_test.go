package ingest

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
)

func TestMACListFormatsAndSignedURLs(t *testing.T) {
	const device = "02:00:00:00:00:42"
	const base = "https://subscriber.example/portal"
	const playlist = base + "/get.php?ticket=example%2Bvalue&mac=02%3A00%3A00%3A00%3A00%3A42"
	const guide = "https://subscriber.example/guide"
	cases := map[string]string{
		"labelled fields":        "Portal URL: " + base + "\nMAC: " + device + "\nPlaylist URL: " + playlist,
		"same line":              "Portal URL: " + base + " MAC: " + device + " Playlist URL: " + playlist,
		"table":                  base + " | " + device + " | " + playlist,
		"whitespace":             base + "   " + device + "   " + playlist,
		"issued link":            playlist,
		"encoded issued link":    base64.RawURLEncoding.EncodeToString([]byte(playlist)),
		"issued link beside MAC": "URL: " + playlist + "\nMAC: " + device,
		"json":                   `{"accounts":[{"portal_url":"` + base + `","playlist_url":"` + playlist + `","mac":"` + device + `","guide_url":"` + guide + `"}]}`,
		"json without base":      `[{"mac":"` + device + `","playlist_url":"` + playlist + `"}]`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != "lists.example" {
					t.Fatal("fetched provider while parsing list")
				}
				return portalResponse(200, body), nil
			})}
			input := base64.RawStdEncoding.EncodeToString([]byte("https://lists.example/accounts"))
			got, err := (Resolver{Client: client}).ResolveLists(context.Background(), input)
			if err != nil || len(got.Portals) != 1 || len(got.Entries) != 0 || len(got.Warnings) != 0 || calls != 1 {
				t.Fatalf("portals=%d entries=%d warnings=%v err=%v", len(got.Portals), len(got.Entries), got.Warnings, err)
			}
			p := got.Portals[0]
			if p.MAC != device || p.PortalURL != base || p.PlaylistURL != playlist {
				t.Fatal("record or original signed URL changed")
			}
			if name == "json" && p.GuideURL != guide {
				t.Fatal("guide lost")
			}
		})
	}
	t.Run("operator URL submitted directly", func(t *testing.T) {
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unnecessary request"); return nil, nil })}
		got, err := (Resolver{Client: client}).ResolveLists(context.Background(), base64.RawStdEncoding.EncodeToString([]byte(playlist)))
		if err != nil || len(got.Portals) != 1 || got.Portals[0].PlaylistURL != playlist {
			t.Fatal("direct encoded operator URL lost")
		}
	})
}

func TestMixedDeviceListUpgradeAndBadRecords(t *testing.T) {
	body := `Portal: http://subscriber.example/c/
├─• Mac ➤ 02:00:00:00:00:42
Portal: http://subscriber.example
MAC: 02:00:00:00:00:42
Playlist URL: https://subscriber.example/export?ticket=example
Portal: http://subscriber.example
MAC: 02:00:00:00:00:43
Portal: https://invalid.example
MAC: ff:ff:ff:ff:ff:ff
Playlist URL: https://private.example/invalid
Host: https://other.example
User: fixture
Pass: fixture
https://live.example/regular.ts`
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return portalResponse(200, body), nil })}
	got, err := (Resolver{Client: client}).ResolveLists(context.Background(), "https://lists.example/mixed")
	if err != nil || len(got.Portals) != 2 || len(got.Entries) != 2 || len(got.Warnings) != 1 || got.Duplicates != 1 {
		t.Fatalf("ordinary=%d portal=%d warnings=%v dup=%d err=%v", len(got.Entries), len(got.Portals), got.Warnings, got.Duplicates, err)
	}
	if got.Portals[0].NeedsPlaylist() || !got.Portals[1].NeedsPlaylist() || got.Portals[0].MAC == got.Portals[1].MAC {
		t.Fatal("credentials crossed device records")
	}
	if strings.Contains(strings.Join(got.Warnings, " "), "example") {
		t.Fatal("URL in diagnostics")
	}
}

func TestMixedJSONPortalAndOrdinarySources(t *testing.T) {
	body := `[{"portal_url":"https://portal.example","mac":"02:00:00:00:00:42","playlist_url":"https://portal.example/export"},{"url":"https://streams.example/tv.ts","name":"Test Station","tvg_id":"station.guide"},{"server":"https://other.example","username":"subscriber","password":"fixture"}]`
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return portalResponse(200, body), nil })}
	got, err := (Resolver{Client: client}).ResolveLists(context.Background(), "https://lists.example/combined.json")
	if err != nil || len(got.Portals) != 1 || len(got.Entries) != 2 || got.Entries[0].TVGID != "station.guide" || got.Entries[1].Kind != "xtream" {
		t.Fatalf("portals=%d ordinary=%d err=%v", len(got.Portals), len(got.Entries), err)
	}
}

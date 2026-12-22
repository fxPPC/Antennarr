package ingest

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestPlaylistLogoMetadata(t *testing.T) {
	const icon = "https://art.example/one,two.png?z=1&a=2"
	playlist := `#EXTM3U
#EXTINF:-1 tvg-id="one" logo="https://art.example/old.png" tvg-logo="` + icon + `",One
https://media.example/one.ts
#EXTINF:-1,Two tvg-logo="https://art.example/display.png"
https://media.example/two.ts
#EXTINF:-1 tvg-logo="https://art.example/unused.png",Unused
#EXTINF:-1,Three
https://media.example/three.ts
#EXTINF:-1 TVG-LOGO="http://art.example/four.png" tvg-name="Four",
https://media.example/live/u/p/4.ts
#EXTINF:-1 logo="https://art.example/five.png",Five
https://media.example/five.ts
`
	for _, input := range []string{playlist, base64.StdEncoding.EncodeToString([]byte(playlist))} {
		rows, err := Parse([]byte(input))
		if err != nil || len(rows) != 5 {
			t.Fatalf("parsed %d rows: %v", len(rows), err)
		}
		if rows[0].LogoURL != icon || rows[0].TVGID != "one" || rows[1].LogoURL != "" || rows[2].LogoURL != "" || rows[3].LogoURL != "http://art.example/four.png" || rows[3].Name != "Four" || rows[4].LogoURL != "https://art.example/five.png" {
			t.Fatal("lost or misassigned playlist logo")
		}
		b, err := json.Marshal(rows[0])
		if err != nil || strings.Contains(string(b), "art.example") {
			t.Fatal("provider logo URL included in serialised entry")
		}
	}
}

func TestInvalidProviderLogoDoesNotRejectPlayback(t *testing.T) {
	for _, raw := range []string{"file:///private", "/art.png", "https://localhost/image", "http://127.0.0.1/", "https://user:password@art.example/", "https://art.example/a#secret", "https://art.example/" + strings.Repeat("a", 8192)} {
		rows, err := Parse([]byte(`#EXTINF:-1 tvg-logo="` + raw + `",One
https://media.example/one.ts`))
		if err != nil || len(rows) != 1 || rows[0].LogoURL != "" || rows[0].Name != "One" {
			t.Fatal("invalid logo disrupted playlist import")
		}
	}
}

func TestPortalLogoIsIndependentOfPlaybackIdentity(t *testing.T) {
	a := PortalAccount{PortalURL: "https://operator.example", MAC: "02:00:00:00:00:01", PlaylistURL: "https://operator.example/list"}
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return portalResponse(200, `#EXTM3U
#EXTINF:0 tvg-logo="https://art.example/a.png",One
/one.ts
#EXTINF:0 tvg-logo="https://art.example/b.png",One
/one.ts
#EXTINF:0 tvg-logo="http://127.0.0.1/logo",Two
/two.ts
`), nil
	})}
	rows, err := a.Channels(t.Context(), client)
	if err != nil || len(rows) != 2 || rows[0].LogoURL != "https://art.example/a.png" || rows[1].LogoURL != "" {
		t.Fatalf("portal playback changed with artwork: %d rows, %v", len(rows), err)
	}
}

func TestXtreamOptionalStreamIcon(t *testing.T) {
	body := `[
		{"name":"One","stream_id":1,"stream_icon":"https:\/\/art.example\/one.png"},
		{"stream_id":2,"stream_icon":null},
		{"stream_id":3,"stream_icon":{"name":"unknown"}},
		{"stream_id":4,"stream_icon":0},
		{"stream_id":5,"stream_icon":"http://10.0.0.1/"},
		{"stream_id":6}
	]`
	rows, err := catalogueReader(body).Live(t.Context(), Entry{Endpoint: "https://fixture.example", LogoURL: "https://art.example/old.png"})
	if err != nil || len(rows) != 6 || rows[0].LogoURL != "https://art.example/one.png" {
		t.Fatalf("unexpected Xtream response: %d rows, %v", len(rows), err)
	}
	for _, row := range rows[1:] {
		if row.LogoURL != "" {
			t.Fatal("invalid or inherited artwork on Xtream stream")
		}
	}
}

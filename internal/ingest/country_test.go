package ingest

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestPlaylistCountryParsing(t *testing.T) {
	cases := []struct{ attrs, want string }{
		{`tvg-country="NO"`, "NO"},
		{`TVG-COUNTRY = "  uk "`, "GB"},
		{`tvg-country="gb"`, "GB"},
		{`tvg-country="gBr"`, "GB"},
		{`tvg-country="ARG"`, "AR"},
		{`tvg-country="IT"`, "IT"},
		{`tvg-country="IN"`, "IN"},
		{`group-title="NO,DE"`, ""},
		{`group-title="North tvg-country=NO Europe"`, ""},
		{`x-tvg-country="US"`, ""},
		{`tvg-country=""`, AmbiguousCountry},
		{`tvg-country="NO,DE"`, AmbiguousCountry},
		{`tvg-country="NO NO"`, AmbiguousCountry},
		{`tvg-country="UK;GB"`, AmbiguousCountry},
		{`tvg-country="NO|DE"`, AmbiguousCountry},
		{`tvg-country="NO/DE"`, AmbiguousCountry},
		{`tvg-country="NO" tvg-country="DE"`, AmbiguousCountry},
		{`tvg-country="NO" TVG-COUNTRY="NO"`, AmbiguousCountry},
		{`tvg-country="ZZ"`, AmbiguousCountry},
		{`tvg-country="EU"`, AmbiguousCountry},
		{`tvg-country="N/A"`, AmbiguousCountry},
		{`tvg-country="unknown NO"`, AmbiguousCountry},
		{`tvg-country="uſ"`, AmbiguousCountry},
		{`tvg-country="NO"DE`, AmbiguousCountry},
		{`tvg-country=NO`, AmbiguousCountry},
		{`tvg-country='NO'`, AmbiguousCountry},
		{`tvg-country`, AmbiguousCountry},
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for i, tc := range cases {
		fmt.Fprintf(&b, "#EXTINF:0 %s tvg-id=\"station\" tvg-logo=\"https://art.example/a.png\",Example\nhttps://provider.example/live/u/p/%d.ts\n", tc.attrs, i)
	}
	b.WriteString("#EXTINF:0 tvg-country=\"FR\",Unused\n#EXTINF:0,Example tvg-country=\"GB\"\nhttps://provider.example/new.ts\n")
	b.WriteString("#EXTINF:0 tvg-country=\"IT\",Account only\nhttps://provider.example/get.php?username=u&password=p\nhttps://provider.example/plain.ts\n")
	for _, input := range []string{b.String(), base64.StdEncoding.EncodeToString([]byte(b.String()))} {
		rows, err := Parse([]byte(input))
		if err != nil || len(rows) != len(cases)+3 {
			t.Fatalf("%d rows: %v", len(rows), err)
		}
		for i, tc := range cases {
			r := rows[i]
			if r.Region != tc.want || r.Name != "Example" || r.TVGID != "station" || r.LogoURL != "https://art.example/a.png" {
				t.Errorf("%q: region %q, want %q, name %q, guide %q, icon %q", tc.attrs, r.Region, tc.want, r.Name, r.TVGID, r.LogoURL)
			}
		}
		for _, r := range rows[len(cases):] {
			if r.Region != "" {
				t.Errorf("country leaked into %q: %q", r.Name, r.Region)
			}
		}
	}
}

func TestPortalCountryIdentity(t *testing.T) {
	a := PortalAccount{PortalURL: "https://operator.example", MAC: "02:00:00:00:00:01", PlaylistURL: "https://operator.example/export"}
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return portalResponse(200, `#EXTM3U
#EXTINF:0 tvg-country="NO",VOX HD
/no
#EXTINF:0 tvg-country="DE",VOX HD
/de
#EXTINF:0 tvg-country="UK",Sky Atlantic HD
/gb
#EXTINF:0 tvg-country="GB",Sky Atlantic HD
/gb
#EXTINF:0 tvg-country="GB;IT",Example
/unknown
#EXTINF:0,Other
/other`), nil
	})}
	rows, err := a.Channels(t.Context(), client)
	if err != nil || len(rows) != 5 || rows[0].Key == rows[1].Key {
		t.Fatalf("got %d stations: %v", len(rows), err)
	}
	for i, expected := range []string{"NO", "DE", "GB", AmbiguousCountry, ""} {
		if rows[i].Region != expected {
			t.Errorf("row %d: got %q, want %q", i, rows[i].Region, expected)
		}
	}
}

func TestPlaylistDuplicateCountryEvidence(t *testing.T) {
	const header = "#EXTM3U\n"
	const first = "#EXTINF:-1 tvg-country=\"NO\",VOX HD\nhttps://provider.example/1.ts\n"
	const second = "#EXTINF:-1 tvg-country=\"DE\",VOX HD\nhttps://provider.example/1.ts\n"
	for _, data := range []string{first + second, second + first + second} {
		rows, err := Parse([]byte(header + data))
		if err != nil || len(rows) < 2 {
			t.Fatalf("got %d entries: %v", len(rows), err)
		}
		for _, row := range rows {
			if row.Region != AmbiguousCountry {
				t.Errorf("conflicting duplicate resolved as %q", row.Region)
			}
		}
	}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/first.m3u":
			return portalResponse(200, header+first), nil
		case "/second.m3u":
			return portalResponse(200, header+second), nil
		default:
			return portalResponse(200, header+first+second), nil
		}
	})}
	report, err := (Resolver{Client: client}).ResolveLists(t.Context(), "https://provider.example/first.m3u\nhttps://provider.example/second.m3u")
	if err != nil || report.Duplicates != 1 || len(report.Entries) != 1 || report.Entries[0].Region != AmbiguousCountry {
		t.Fatalf("conflicting catalogue pages: %d entries, %d duplicates, %v", len(report.Entries), report.Duplicates, err)
	}
	a := PortalAccount{PortalURL: "https://provider.example", MAC: "02:00:00:00:00:01", PlaylistURL: "https://provider.example/export"}
	if rows, err := a.Channels(t.Context(), client); err != nil || len(rows) != 0 {
		t.Fatalf("conflicting portal entries: %d, %v", len(rows), err)
	}
}

package ingest

import (
	"context"
	"net/http"
	"testing"
)

func TestPortalResolvesOperatorExportReferences(t *testing.T) {
	a := PortalAccount{PortalURL: "https://operator.example", MAC: "02:00:00:00:00:01", PlaylistURL: "https://operator.example/account/export?ticket=fixture"}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/account/export" {
			out := portalResponse(302, "")
			out.Header.Set("Location", "/exports/today/lineup.m3u?ticket=rotated")
			return out, nil
		}
		if r.URL.Path != "/exports/today/lineup.m3u" {
			t.Fatalf("unexpected fetch %v", r.URL)
		}
		return portalResponse(200, `#EXTM3U url-tvg="../listings.xml"
#EXTINF:0 tvg-id="station.one" group-title="News, local",Local, live
../tv/one.ts?key=current
#EXTINF:0,Station Two
/stream/two
`), nil
	})}
	rows, err := a.Channels(context.Background(), client)
	if err != nil || len(rows) != 2 {
		t.Fatalf("relative export: %+v %v", rows, err)
	}
	if rows[0].URL != "https://operator.example/exports/tv/one.ts?key=current" || rows[0].Name != "Local, live" || rows[0].TVGID != "station.one" || rows[1].URL != "https://operator.example/stream/two" || a.XMLTV() != "https://operator.example/exports/listings.xml" {
		t.Fatalf("resolved rows %+v, guide %q", rows, a.XMLTV())
	}
}
func TestPortalOnlyReadsAttributesBeforeDisplayName(t *testing.T) {
	a := PortalAccount{PortalURL: "https://operator.example", MAC: "02:00:00:00:00:01", PlaylistURL: "https://operator.example/account/export"}
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return portalResponse(200, `#EXTM3U
#EXTINF:0 tvg-id="station.one",Testing tvg-id="display text", live
https://operator.example/one
`), nil
	})}
	rows, err := a.Channels(context.Background(), client)
	if err != nil || len(rows) != 1 || rows[0].TVGID != "station.one" || rows[0].Name != `Testing tvg-id="display text", live` {
		t.Fatalf("got %+v, %v", rows, err)
	}
}

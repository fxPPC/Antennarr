package ingest

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPlaylistDisplayNameAndGuideAttributes(t *testing.T) {
	playlist := `#EXTM3U
#EXTINF:-1 tvg-id="wla" group-title="West, local",News, Los Angeles
https://media.example/news
#EXTINF:-1 tvg-id="two",Testing tvg-id="part of the name"
https://media.example/two
#EXTINF:-1 tvg-name="Music, live" group-title="Music, local",
https://media.example/music
#EXTINF:-1 tvg-name="Fallback without delimiter" tvg-id="fallback"
https://media.example/other
#EXTINF:-1 tvg-id="unfinished",Unused
#EXTINF:-1,New channel
https://media.example/new
`
	for _, input := range []string{playlist, base64.StdEncoding.EncodeToString([]byte(playlist))} {
		const listURL = "https://lists.example/subscriber/channels.m3u"
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != listURL {
				t.Fatalf("unexpected request to %s", r.URL)
			}
			return &http.Response{Request: r, StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(input))}, nil
		})}
		report, err := (Resolver{Client: client}).ResolveLists(context.Background(), listURL)
		rows := report.Entries
		want := [][2]string{{"News, Los Angeles", "wla"}, {`Testing tvg-id="part of the name"`, "two"}, {"Music, live", ""}, {"Fallback without delimiter", "fallback"}, {"New channel", ""}}
		if err != nil || len(rows) != len(want) {
			t.Fatalf("imported %d rows: %v", len(rows), err)
		}
		for i, row := range rows {
			if row.Name != want[i][0] || row.TVGID != want[i][1] {
				t.Errorf("row %d: name %q, guide ID %q, want %q", i, row.Name, row.TVGID, want[i])
			}
		}
	}
}

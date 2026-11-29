// This fixture runs against the previous release's source using a Go overlay.
package alpha12

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"antennarr/internal/catalog"
	"antennarr/internal/guide"
	"antennarr/internal/ingest"
)

func TestSeedPreviousAlpha(t *testing.T) {
	root := os.Getenv("ANTENNARR_UPGRADE_SEED")
	if root == "" {
		t.Skip("requires disposable previous-alpha appdata")
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := catalog.OpenWithDefaults(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cfg := ingest.PortalAccount{
		PortalURL:   "https://upgrade.example.invalid/c",
		PlaylistURL: "https://upgrade.example.invalid/subscriber.m3u",
		MAC:         "02:00:00:00:00:42",
	}
	ctx := context.Background()
	// Keep the upgrade guide valid throughout a build, backup, and restore.
	// The short two-programme handoff used by the DVR trial has a different lifetime.
	const stamp = "20060102150405 -0700"
	now := time.Now().UTC()
	const feed = "https://guide.example.invalid/upgrade.xml"
	xmltv := fmt.Sprintf(`<tv><channel id="NYFIX"><display-name>New York Fixture</display-name></channel>
        <programme channel="NYFIX" start="%s" stop="%s"><title>New York Fixture on Air</title></programme></tv>`,
		now.Add(-time.Hour).Format(stamp), now.Add(24*time.Hour).Format(stamp))
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.String() {
		case feed:
			body = xmltv
		case cfg.PlaylistURL:
			body = "#EXTM3U\n#EXTINF:-1 tvg-id=\"UPGRADE\",Subscription fixture\nhttps://upgrade.example.invalid/stream.ts\n"
		default:
			return nil, fmt.Errorf("unexpected fixture request: %s", r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	profile, err := store.AddProfilePreset("us-nyc")
	if err != nil {
		t.Fatal(err)
	}
	profile.Enabled = true
	if _, err = store.SaveProfile(profile); err != nil {
		t.Fatal(err)
	}
	channel := catalog.LineupChannel{ID: "test-1", Number: "7", Name: "New York Fixture", Region: "US", Enabled: true}
	if err = store.ImportLineupForProfile(profile.ID, catalog.Lineup{Version: 1, Channels: []catalog.LineupChannel{channel}}); err != nil {
		t.Fatal(err)
	}
	service, err := guide.New(store, client)
	if err != nil {
		t.Fatal(err)
	}
	if err = service.SetFeed(ctx, profile.ID, feed); err != nil {
		t.Fatal(err)
	}
	if err = service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	var stationID string
	if err = store.DB.QueryRow("SELECT id FROM guide_stations WHERE profile_id=? AND station=?", profile.ID, "NYFIX").Scan(&stationID); err != nil {
		t.Fatal(err)
	}
	if err = service.SetPin(ctx, profile.ID, channel.ID, stationID); err != nil {
		t.Fatal(err)
	}
	if err = service.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	channels, err := cfg.Channels(ctx, client)
	if err != nil || len(channels) != 1 {
		t.Fatalf("fixture subscription: %d channels, %v", len(channels), err)
	}
	if _, err = store.SavePortalCatalogue(cfg, channels); err != nil {
		t.Fatal(err)
	}
}

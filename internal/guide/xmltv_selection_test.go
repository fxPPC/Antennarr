package guide

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"antennarr/internal/catalog"
)

// An international provider may put the tuned station after tens of MiB of
// unrelated listings. Keep their descriptors, including ambiguous names, but
// retain only programme rows that could be published for this tuner.
func TestLargeAccountGuideSelectsRosterAndKeepsStationDescriptors(t *testing.T) {
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	header := `<tv source-info-url="https://origin.example"><channel id="other"><display-name>Foreign service</display-name></channel><channel id="other2"><display-name>Foreign service</display-name></channel><channel id="local"><display-name>Local service</display-name></channel>`
	fmt.Fprint(gz, header)
	stamp := `start="20300101230000 +0000" stop="20300102010000 +0000"`
	row := `<programme channel="other" ` + stamp + `><title>Other</title><desc>` + strings.Repeat("x", 8000) + `</desc></programme>`
	for i := 0; i <= maxGuideBytes/len(row); i++ {
		fmt.Fprint(gz, row)
	}
	fmt.Fprint(gz, `<programme channel="local" `+stamp+`><title>Late local listing</title></programme></tv>`)
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC).Unix()
	origin := "provider.example"
	run := refreshRun{in: inputs{labels: map[string]map[string][]string{"p": {"local service": {"c"}}}}}
	selected := run.accountStations(&job{owner: new(catalog.GuideRoster), scope: map[string]bool{"p": true}})
	stations, err := parseSelectedSource(bytes.NewReader(compressed.Bytes()), now, &origin, selected)
	if err != nil || origin != "origin.example" || len(stations) != 3 {
		t.Fatalf("station inventory or provenance: count=%d origin=%s err=%v", len(stations), origin, err)
	}
	for _, id := range []string{"other", "other2"} {
		if s := stations[id]; s == nil || s.displayName() != "Foreign service" || len(s.programmes) != 0 {
			t.Fatalf("unrelated station %s: %+v", id, s)
		}
	}
	if s := stations["local"]; s == nil || len(s.programmes) != 1 || s.programmes[0].Title != "Late local listing" {
		t.Fatalf("selected late programme missing: %+v", s)
	}
	// If these rows genuinely belong to selected stations, enforce the
	// retention limit and allow the station-specific fallback to run.
	all := func(string, *station) bool { return true }
	if s, err := parseSelectedSource(bytes.NewReader(compressed.Bytes()), now, &origin, all); s != nil || !errors.Is(err, errGuideSelectedBytes) {
		t.Fatalf("schedule retention bound: stations=%d err=%v", len(s), err)
	}
}

func TestAccountGuideElementBoundAndLateDescriptor(t *testing.T) {
	origin := "provider.example"
	now := int64(1200)
	selectLocal := func(origin string, st *station) bool { return st.displayName() == "Local" }
	raw := `<tv><programme channel="unknown" start="19700101001500 +0000" stop="19700101002500 +0000"><title>Published early</title></programme><channel id="unknown"><display-name>Local</display-name></channel></tv>`
	s, err := parseSelectedSource(strings.NewReader(raw), now, &origin, selectLocal)
	if err != nil || len(s["unknown"].programmes) != 1 {
		t.Fatalf("programme before channel descriptor: %v %v", s, err)
	}
	raw = `<tv><channel id="foreign"><display-name>Elsewhere</display-name></channel><programme channel="foreign"><desc>` + strings.Repeat("x", maxAccountElementBytes+1) + `</desc></programme></tv>`
	if s, err := parseSelectedSource(strings.NewReader(raw), now, &origin, selectLocal); s != nil || !errors.Is(err, errAccountElementBytes) {
		t.Fatalf("unexpected giant element result: stations=%d err=%v", len(s), err)
	}
}

func TestXMLTVReadTimeoutSurvivesParsing(t *testing.T) {
	r := io.MultiReader(strings.NewReader("<tv>"), iotest.ErrReader(context.DeadlineExceeded))
	if _, err := parseSelectedSource(r, 0, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout reported as %v", err)
	}
}

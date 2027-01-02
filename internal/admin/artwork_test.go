package admin

import (
	"antennarr/internal/catalog"
	"antennarr/internal/logos"
	"testing"
)

func TestChannelArtworkVisibility(t *testing.T) {
	c := catalog.Channel{ID: "channel", Enabled: true}
	if _, got := channelArtwork(c, catalog.LogoInfo{}, map[string]logos.Diagnostic{}, false); got.State != "disabled" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		cache         catalog.LogoInfo
		worker        map[string]logos.Diagnostic
		source, state string
	}{
		{catalog.LogoInfo{}, nil, "", "pending"},
		{catalog.LogoInfo{}, map[string]logos.Diagnostic{}, "", "missing"},
		{catalog.LogoInfo{}, map[string]logos.Diagnostic{"channel": {State: "ready"}}, "", "pending"},
		{catalog.LogoInfo{Revision: "ok", Source: "guide:private"}, nil, "guide", "ready"},
		{catalog.LogoInfo{Revision: "ok", Source: "stream:private"}, map[string]logos.Diagnostic{"channel": {State: "retry"}}, "stream", "retry"},
		{catalog.LogoInfo{Custom: true}, map[string]logos.Diagnostic{"channel": {State: "retry"}}, "custom", "ready"},
	} {
		source, d := channelArtwork(c, tc.cache, tc.worker, true)
		if source != tc.source || d.State != tc.state {
			t.Errorf("got %q %+v", source, d)
		}
	}
}

func TestSharedArtworkIsTunerScoped(t *testing.T) {
	row := channelView{Channel: catalog.Channel{Enabled: true, ProfileID: "one"}, LogoRevision: "same"}
	rows := []channelView{row, row, row, row, row, row}
	rows[2].ProfileID = "two"
	rows[3].Enabled = false
	rows[4].LogoCustom = true
	rows[5].LogoRevision = ""
	flagSharedArtwork(rows)
	for i, r := range rows {
		if i < 2 && r.LogoShared != 2 || i >= 2 && r.LogoShared != 0 {
			t.Fatalf("row %d: %+v", i, r)
		}
	}
}

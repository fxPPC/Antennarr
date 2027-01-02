package catalog

import (
	"fmt"
	"strings"
	"testing"

	"antennarr/internal/ingest"
)

// Exercise the real playlist parser with every city present at the same
// time. Bare station brands are ambiguous across markets, so tvg-country
// supplies the country. Local broadcasts still need their station callsign.
func TestPlaylistCountriesAllPresets(t *testing.T) {
	var channels []channelMatcher
	var playlist strings.Builder
	playlist.WriteString("#EXTM3U\n")
	for _, preset := range tunerPresets {
		list, err := preset.channels()
		if err != nil || len(list) == 0 {
			t.Fatalf("%s: empty preset or error: %v", preset.profile.Preset, err)
		}
		for _, ch := range list {
			ch.ProfileID = preset.profile.Preset
			ch.ID = ch.ProfileID + "-" + ch.Number
			channels = append(channels, compileChannel(ch))
			title := ch.Name
			if ch.Station != "" && !strings.Contains(strings.ToUpper(title), ch.Station) {
				title += " " + ch.Station
			}
			foreign := "us"
			if preset.profile.Country == "US" {
				foreign = "de"
			}
			for variant, row := range []struct{ label, guide string }{
				{title + " HD", ""},
				{title + " +1", ""},
				{title + " HD", "ForeignService." + foreign},
			} {
				fmt.Fprintf(&playlist, "#EXTINF:-1 tvg-country=%q tvg-id=%q,%s\nhttps://provider.example/%s/%d.ts\n",
					preset.profile.Country, row.guide, row.label, ch.ID, variant)
			}
		}
	}
	groups := groupMatchers(channels)
	rows, err := ingest.Parse([]byte(playlist.String()))
	if err != nil || len(rows) != 3*len(channels) || len(groups) != len(tunerPresets) {
		t.Fatalf("%d profiles, %d channels, %d records: %v", len(groups), len(channels), len(rows), err)
	}
	for i, row := range rows {
		want := channels[i/3].channel
		label := sourceLabelWithID(row.Name, row.Region, row.TVGID)
		got := resolveProfileGroups(groups, label, row.TVGID, nil)
		if i%3 == 0 && (len(got) != 1 || got[0].channel.ID != want.ID) {
			t.Errorf("%s %q (%s): expected one local match, got %d", want.ID, row.Name, row.Region, len(got))
		} else if i%3 != 0 && len(got) != 0 {
			t.Errorf("%s %q (%s) with ID %q matched %s", want.ID, row.Name, row.Region, row.TVGID, got[0].channel.ID)
		}
	}
	t.Logf("%d presets, %d stations, %d delayed or conflicting entries", len(groups), len(channels), 2*len(channels))
}

func TestPlaylistCountryConflictsAcrossTuners(t *testing.T) {
	s, err := OpenWithDefaults(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, market := range []string{"de-berlin", "no-oslo", "uk-london", "it-rome", "us-nyc", "fr-paris"} {
		p, err := s.AddProfilePreset(market)
		if err != nil {
			t.Fatal(err)
		}
		p.Enabled = true
		if _, err = s.SaveProfile(p); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct{ country, label, guide, preset string }{
		{"NO", "VOX HD", "", "no-oslo"},
		{"DE", "VOX HD", "", "de-berlin"},
		{"IT", "Sky Atlantic HD", "", "it-rome"},
		{" UK ", "GB | Sky Atlantic HD", "skyatlantic.gb", "uk-london"},
		{"gb", "UK | Sky Atlantic HD", "skyatlantic.uk", "uk-london"},
		{"FR", "TMC HD", "", "fr-paris"},
		{"NO", "DE | VOX HD", "", ""},
		{"DE", "NO | VOX HD", "", ""},
		{"NO", "VOX HD", "vox.de", ""},
		{"DE", "VOX HD", ".no", ""},
		{"UK", "Sky Atlantic HD", ".it", ""},
		{"US", "TMC HD", ".fr", ""},
		{"NO", "VOX HD", "123456", ""},
		{"IT", "Sky Atlantic HD", "skyatlantic.uk", ""},
		{"GB", "Sky Atlantic HD", "bbconelondon.uk", ""},
		{"FR", "TMC HD", "tmc.us", ""},
		{"US", "CBS HD", "kcal.us", ""},
		{"US", "CBS HD", "wcbs.us", "us-nyc"},
		{"DE,NO", "VOX HD", "", ""},
		{"NO/GB", "VOX HD", "vox.de", ""},
		{"ZZ", "DE | VOX HD", "vox.de", ""},
		{"N/A", "VOX HD", "", ""},
		{"unknown NO", "VOX HD", "", ""},
		{`DE" tvg-country="NO`, "VOX HD", "", ""},
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for i, tc := range cases {
		fmt.Fprintf(&b, "#EXTINF:-1 tvg-country=\"%s\" tvg-id=%q tvg-logo=\"https://art.example/%d.png\",%s\nhttps://provider.example/%d.ts\n", tc.country, tc.guide, i, tc.label, i)
	}
	rows, err := ingest.Parse([]byte(b.String()))
	if err != nil || len(rows) != len(cases) {
		t.Fatalf("got %d entries: %v", len(rows), err)
	}
	relevant, err := s.RelevantEntries(rows)
	if err != nil {
		t.Fatal(err)
	}
	discovered := make(map[string]bool)
	for _, row := range relevant {
		discovered[row.URL] = true
	}
	if _, err = s.Import(rows, "playlist"); err != nil {
		t.Fatal(err)
	}
	for i, tc := range cases {
		var got string
		var n int
		err := s.DB.QueryRow(`SELECT count(*),coalesce(max(p.preset_id),'') FROM stream_logos l
			LEFT JOIN mappings m ON m.stream_id=l.stream_id AND m.enabled=1
			LEFT JOIN channels c ON c.id=m.channel_id LEFT JOIN output_profiles p ON p.id=c.profile_id
			WHERE l.url=?`, rows[i].LogoURL).Scan(&n, &got)
		if err != nil || n != 1 || got != tc.preset || discovered[rows[i].URL] != (tc.preset != "") {
			t.Errorf("%+v: discovery %t, saved rows %d, matched %q: %v", tc, discovered[rows[i].URL], n, got, err)
		}
	}
}

func TestPlaylistCountryReimportAndReview(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	oslo := addTestProfile(t, s, "oslo", "NO")
	de := saveProfileTestChannel(t, s, "primary", "VOX", "DE")
	no := saveProfileTestChannel(t, s, oslo.ID, "VOX", "NO")
	if err := s.EnableRosters(RosterPolicy{Target: 2, Preference: "stability", Race: 2}); err != nil {
		t.Fatal(err)
	}
	var id int64
	load := func(country, want string, refresh bool) {
		t.Helper()
		raw := fmt.Sprintf("#EXTM3U\n#EXTINF:-1 tvg-country=%q,VOX HD\nhttps://provider.example/live/test/sub/1.ts\n", country)
		rows, err := ingest.Parse([]byte(raw))
		if err != nil || len(rows) != 1 {
			t.Fatal(err)
		}
		if refresh {
			rows[0].Region = ""
			_, err = s.ImportDiscoveredCatalogue(rows)
		} else {
			_, err = s.Import(rows, "playlist")
		}
		if err != nil {
			t.Fatal(err)
		}
		var n int
		var got string
		var sid int64
		err = s.DB.QueryRow(`SELECT count(*),max(s.id),coalesce(max(m.channel_id),'')
			FROM streams s LEFT JOIN mappings m ON m.stream_id=s.id AND m.enabled=1`).Scan(&n, &sid, &got)
		if err != nil || n != 1 || got != want || (id != 0 && sid != id) {
			t.Fatalf("country %q, refresh %t: got %d rows, station %q, stream %d, want %q: %v", country, refresh, n, got, sid, want, err)
		}
		id = sid
	}
	load("NO", no.ID, false)
	load("", no.ID, true)
	if err := s.Record(id, Result{Success: true}); err != nil {
		t.Fatal(err)
	}
	load("NO,DE", "", false)
	load("", "", true)
	var count int
	if err := s.DB.QueryRow("SELECT count(*) FROM roster WHERE stream_id=?", id).Scan(&count); err != nil || count != 0 {
		t.Errorf("ambiguous country retained %d old roster entries: %v", count, err)
	}
	// The invalid field should block automatic assignments but not explicit
	// review. A corrected playlist still overrides a contradictory assignment.
	if err = s.Map(de.ID, id, true); err != nil {
		t.Fatal(err)
	}
	load("DE,NO", de.ID, false)
	load("NO", no.ID, false)
	oslo.Enabled = false
	if _, err = s.SaveProfile(oslo); err != nil {
		t.Fatal(err)
	}
	noRow, _ := ingest.FromURL("https://provider.example/other.ts", "VOX HD", "")
	noRow.Region = "NO"
	if got, err := s.RelevantEntries([]ingest.Entry{noRow}); err != nil || len(got) != 0 {
		t.Fatalf("disabled tuner leaked Norwegian feed to Berlin: %d, %v", len(got), err)
	}
	load("DE", de.ID, false)
}

func TestPortalCountryPersistsOnImport(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	addTestProfile(t, s, "oslo", "NO")
	saveProfileTestChannel(t, s, "primary", "VOX", "DE")
	no := saveProfileTestChannel(t, s, "oslo", "VOX", "NO")
	account := ingest.PortalAccount{PortalURL: "https://operator.example", PlaylistURL: "https://operator.example/list", MAC: "02:00:00:00:00:01"}
	row := ingest.PortalChannel{Key: fingerprint("oslo"), Name: "VOX HD", Region: "NO", URL: "https://media.example/1"}
	if _, err := s.SavePortalCatalogue(account, []ingest.PortalChannel{row}); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := s.DB.QueryRow("SELECT channel_id FROM mappings WHERE enabled=1").Scan(&got); err != nil || got != no.ID {
		t.Fatalf("got %q, want %q: %v", got, no.ID, err)
	}
}

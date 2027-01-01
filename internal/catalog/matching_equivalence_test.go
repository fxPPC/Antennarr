package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"testing"

	"antennarr/internal/ingest"
)

func equivHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Baselines come from 6afc974a with the NYC change and this test harness.
// Review any change to the matching decisions before updating the digests.
func TestEquivDump(t *testing.T) {
	var labels []string
	add := func(s string) { labels = append(labels, s) }
	fixed := []string{
		"5 | UK", "5USA", "Five USA", "Racing UK", "Racing", "Discovery (ID)", "Investigation Discovery (ID)",
		"Ultra HD", "Ultra-HD", "ESPNews UHD", "ESPNUHD", "HBOFHD", "USA | CNN", "IN | MTV", "MTV (IN)",
		"CNN International", "CNN West", "DiscoveryChannelPacific.us", "Legend Xtra +1", "CNN.us", "CNN.in",
		"Hindi - News | Star Plus", "Discovery (ID) HD", "Sport 1 FHD", "Sport 1 FHD+", "1. CNN", "12: BBC One",
		"#=*=== UK Channels ===*=#", "TV 2 HD", "5 USA", "MTV 1", "Fox News Channel", "MS NOW", "MSNBC",
		"Animal Planet", "AnimalPlanet", "The Learning Channel", "TLC", "VH1", "VH 1", "Bollywood HD",
		"CAFR | Radio Canada", "ᴮᴱ | La Une", "SW | SRF 1", "Swiss 1", "ABC 1", "ABC1", "[ABC]", "ABC HD",
		"HBO +1", "CinemaxPacific.us", "Canal+", "Canal Plus", "MBC 2", "MBC ACTION", "TVE 1", "Televisión Española",
		"MTV 90s", "MTV LIVE HD", "NBA TV", "NBA.tv", "Sky Sports 1", "SkySportsF1", "beIN SPORTS 1 HD",
	}
	labels = append(labels, fixed...)
	// Build label variants from every preset channel; channel names and aliases
	// carry the tricky identities this code is written for.
	for _, preset := range tunerPresets {
		chs, e := presetChannels(preset.profile.Preset)
		if e != nil {
			t.Fatal(e)
		}
		for _, c := range chs {
			base := c.Name
			if c.Region != "" {
				add(c.Region + " | " + base)
				add(c.Region + ": " + base)
			}
			add("Live " + base)
			add(base + " HD")
			add(base + " FHD")
			add(base + " UHD")
			add(base + " 1080p")
			add(base + " +")
			add("1. " + base)
			for _, a := range c.Aliases {
				a = strings.TrimSpace(a)
				if a == "" || strings.HasPrefix(a, "-") || strings.HasPrefix(a, "@") {
					continue
				}
				add(a)
				add("US: " + a + " HD")
				add("UK: " + a)
			}
		}
	}
	// Cross check guide identity parsing.
	for _, id := range []string{"CNN.us", "cnn.uk", "CNN.in", "CinemaxPacific.us", "BBC.one.london", "MTVPlus1.uk", "TVPuls2.pl", "CanalDeCongreso.mx", "NY.WNBC.us", "nbcwnbc.us", "12345", "", "WEIRD..id", "A.b.ch", "channel.ca", "SVT1.se"} {
		label := sourceLabelWithID("", "", id)
		add(fmt.Sprintf("TVG<%s>=%s|%s|%s|%s", id, label.key, label.country, label.guide.key, label.guide.country))
	}
	// All matchers in one pass, grouped by tuner, like production.
	all := []channelMatcher{}
	for _, preset := range tunerPresets {
		chs, e := presetChannels(preset.profile.Preset)
		if e != nil {
			t.Fatal(e)
		}
		for i := range chs {
			chs[i].ProfileID = preset.profile.Preset
			if chs[i].Region == "" {
				chs[i].Region = preset.profile.Country
			}
			all = append(all, compileChannel(chs[i]))
		}
	}
	groups := groupMatchers(all)
	var b strings.Builder
	for _, label := range labels {
		for _, region := range []string{"", "US", "GB", "IN", "AR", "BE", "CH"} {
			l := sourceLabelWithID(label, region, "")
			fmt.Fprintf(&b, "L %q %q => key=%q country=%q guide=%q/%q words=%q amb=%v arg=%v ind=%q/%q conf=%q\n",
				label, region, l.key, l.country, l.guide.key, l.guide.country, l.words, l.ambiguous, l.argentinaIdentified, l.indianService.key, l.indianService.country, l.confirmedName)
			for _, c := range resolveProfileGroups(groups, l, "", nil) {
				fmt.Fprintf(&b, "  -> %q %q %q\n", c.channel.ProfileID, c.channel.Number, c.channel.Name)
			}
		}
	}
	// Matcher field dump for compileChannel stability.
	for i, m := range all {
		keys := make([]string, 0, len(m.guideKeys))
		for k := range m.guideKeys {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pos := []string{}
		for _, p := range m.positive {
			pos = append(pos, p.key+"/"+p.country)
		}
		neg := append([]string{}, m.negative...)
		negID := append([]string{}, m.negativeIDs...)
		sort.Strings(neg)
		sort.Strings(negID)
		fmt.Fprintf(&b, "M %d %s %s pos=%v neg=%v negID=%v guide=%v station=%q network=%q strict=%v\n",
			i, m.channel.ID, m.channel.Name, pos, neg, negID, keys, m.stationKey, m.networkKey, m.strictGuide)
	}
	const want = "9249691ea19bc46700c3b78f439e58dfe2d0791fea953f0fa333339caccdca9a"
	if got := equivHash(b.String()); got != want {
		t.Fatalf("matching changed across %d labels, got %s, want %s", len(labels), got, want)
	}
}

// TestEquivImportHash imports a deterministic list and dumps the resulting
// catalogue rows that matching and deduplication influence.
func TestEquivImportHash(t *testing.T) {
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	chs, e := presetChannels("us-nyc")
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range chs {
		c.ProfileID = "primary"
		if _, e = s.SaveChannel(c); e != nil {
			t.Fatal(e)
		}
	}
	entries := make([]ingest.Entry, 0, 800)
	for i := 0; i < 400; i++ {
		name := fmt.Sprintf("US: %s HD", chs[i%len(chs)].Name)
		if i%5 == 0 {
			name = fmt.Sprintf("US: Unknown %d", i)
		}
		v, e := ingest.FromURL(fmt.Sprintf("https://provider%d.example/live/u/p/%d.ts", i%3, i), name, fmt.Sprintf("id%d.us", i%17))
		if e != nil {
			t.Fatal(e)
		}
		entries = append(entries, v)
	}
	for i := 0; i < 400; i++ {
		v, e := ingest.FromURL(fmt.Sprintf("https://provider%d.example/live/u/p/%d.ts", i%3, i), fmt.Sprintf("US: Unknown %d", i), "")
		if e != nil {
			t.Fatal(e)
		}
		entries = append(entries, v)
	}
	if _, e = s.Import(entries, "fixture"); e != nil {
		t.Fatal(e)
	}
	// Re-import with renamed entries to exercise update + rematch paths.
	for i := range entries {
		if i%3 == 0 {
			entries[i].Name = fmt.Sprintf("US: %s FHD", chs[(i*7)%len(chs)].Name)
		}
	}
	if _, e = s.Import(entries, "fixture"); e != nil {
		t.Fatal(e)
	}
	var b strings.Builder
	dump := func(q string) {
		rows, e := s.DB.Query(q)
		if e != nil {
			t.Fatal(e)
		}
		defer rows.Close()
		cols, e := rows.Columns()
		if e != nil {
			t.Fatal(e)
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if e := rows.Scan(ptrs...); e != nil {
				t.Fatal(e)
			}
			for i, v := range vals {
				if i > 0 {
					b.WriteByte('\t')
				}
				fmt.Fprintf(&b, "%v", v)
			}
			b.WriteByte('\n')
		}
		if e := rows.Err(); e != nil {
			t.Fatal(e)
		}
	}
	dump("SELECT id,identity,provider,kind,state FROM accounts ORDER BY id")
	dump("SELECT id,account_id,name,tvg_id,region,enabled,state FROM streams ORDER BY id")
	dump("SELECT c.name,m.stream_id,m.enabled,m.origin FROM mappings m JOIN channels c ON c.id=m.channel_id ORDER BY c.name,m.stream_id")
	dump("SELECT number,name,region,enabled,profile_id FROM channels ORDER BY number,name")
	dump("SELECT c.name,r.stream_id FROM roster r JOIN channels c ON c.id=r.channel_id ORDER BY c.name,r.stream_id")
	for _, q := range []string{
		"SELECT name,value FROM settings WHERE name NOT IN ('matching_revision') AND name NOT LIKE 'channel_station:%' ORDER BY name",
	} {
		rows, e := s.DB.Query(q)
		if e != nil {
			t.Fatal(e)
		}
		var count int
		for rows.Next() {
			count++
		}
		rows.Close()
		if e := rows.Err(); e != nil {
			t.Fatal(e)
		}
		fmt.Fprintf(&b, "%d settings rows\n", count)
	}
	const want = "2b9ead28db11962b91f53953b48b3ddf420f6c790d040d87bdbcd9ed1bae27d3"
	if got := equivHash(b.String()); got != want {
		t.Fatalf("import changed, got %s, want %s", got, want)
	}
}

func TestBackupMarkerAcrossInvalidUTF8(t *testing.T) {
	rows, err := ingest.Parse([]byte("#EXTM3U\n#EXTINF:-1,BBC\xc5[BK]\xbfd\nhttps://fixture.invalid/channel.ts\n"))
	if err != nil || len(rows) != 1 {
		t.Fatalf("parse error: %v, count %d", err, len(rows))
	}
	key, _ := channelKey(rows[0].Name, "")
	if key != "bbc" {
		t.Fatalf("want bbc, got %q", key)
	}
}

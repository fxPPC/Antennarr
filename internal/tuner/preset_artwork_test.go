package tuner

import (
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/ingest"
)

// Import the full international lineup together. Each station gets its own
// URL so a valid logo attached to a different market cannot pass this test.
func TestPresetArtworkStaysWithStation(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := catalog.OpenWithDefaults(t.TempDir())
	must(err)
	defer s.Close()
	profiles := []catalog.Profile{}
	var playlist strings.Builder
	playlist.WriteString("#EXTM3U\n")
	want := map[string]string{}
	for _, preset := range catalog.Presets() {
		p, err := s.AddProfilePreset(preset.ID)
		must(err)
		p.Enabled = true
		p, err = s.SaveProfile(p)
		must(err)
		profiles = append(profiles, p)
		channels, err := s.ChannelsForProfile(p.ID)
		must(err)
		if len(channels) != preset.Channels || len(channels) == 0 {
			t.Fatalf("unexpected channel count for %s", preset.ID)
		}
		for _, ch := range channels {
			name := ch.Name
			if ch.Station != "" && !strings.Contains(strings.ToUpper(name), ch.Station) {
				name += " " + ch.Station
			}
			want[ch.ID] = fmt.Sprintf("https://art.example/%d.png", len(want))
			fmt.Fprintf(&playlist, "#EXTINF:-1 tvg-country=%q tvg-logo=%q,%s HD\nhttps://tuner.example/live/a/b/%d.ts\n", p.Country, want[ch.ID], name, len(want))
		}
	}
	entries, err := ingest.Parse([]byte(playlist.String()))
	must(err)
	_, err = s.Import(entries, "fixture")
	must(err)
	options, err := s.StreamLogoOptions(ctx)
	must(err)
	for id, url := range want {
		if len(options[id]) != 1 || options[id][0] != url {
			t.Fatalf("wrong provider artwork for %s", id)
		}
	}

	// Exercise both export formats and tuner isolation with a unique PNG
	// on one channel per city. Other channels must not inherit its icon.
	fleet := &Fleet{Store: s, Template: testServer(t), Ports: config.TunerPorts{First: 9200, Last: 9200 + len(profiles)}}
	for i, p := range profiles {
		channels, err := s.ChannelsForProfile(p.ID)
		must(err)
		ch := channels[0]
		img := image.NewGray(image.Rect(0, 0, 1, 1))
		img.Pix[0] = byte(i)
		var data bytes.Buffer
		must(png.Encode(&data, img))
		must(s.CacheLogo(ctx, ch.ID, want[ch.ID], false, data.Bytes(), time.Now().Add(time.Hour)))
		device := fleet.Handler(p.PortOffset)
		path := fmt.Sprintf("/logos/%x.png", sha256.Sum256(data.Bytes()))
		var guide struct {
			Channels []xmlChannel `xml:"channel"`
		}
		must(xml.Unmarshal(tunerRequest(device, "GET", "/guide.xml").Body.Bytes(), &guide))
		m3u := tunerRequest(device, "GET", "/playlist.m3u").Body.String()
		if len(guide.Channels) != len(channels) || strings.Count(m3u, "tvg-logo=") != 1 {
			t.Fatalf("wrong lineup for %s", p.Preset)
		}
		for _, out := range guide.Channels {
			if out.Name != ch.Name {
				if out.Icon != nil {
					t.Fatalf("image leaked to %s", out.Name)
				}
				continue
			}
			if out.Icon == nil || !strings.HasSuffix(out.Icon.Src, path) || !strings.Contains(m3u, `tvg-logo="`+out.Icon.Src+`"`) {
				t.Fatalf("wrong image link for %s", ch.ID)
			}
		}
		if r := tunerRequest(device, "GET", path); r.Code != 200 || !bytes.Equal(r.Body.Bytes(), data.Bytes()) {
			t.Fatalf("wrong image for %s", ch.ID)
		}
		other := profiles[(i+1)%len(profiles)]
		if tunerRequest(fleet.Handler(other.PortOffset), "GET", path).Code != 404 {
			t.Fatalf("image for %s visible on %s", p.Preset, other.Preset)
		}
	}
	t.Logf("%d stations, %d tuners", len(want), len(profiles))
}

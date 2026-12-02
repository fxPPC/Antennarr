package catalog

import "testing"

func TestCityStationIdentityAcrossTuners(t *testing.T) {
	var all []channelMatcher
	for _, p := range tunerPresets {
		channels, err := p.channels()
		if err != nil {
			t.Fatal(err)
		}
		for _, ch := range channels {
			ch.ProfileID = p.profile.Preset
			ch.ID = ch.ProfileID + "/" + ch.Number
			all = append(all, compileChannel(ch))
		}
	}
	for _, tc := range []struct{ market, name, id, want string }{
		{"be-brussels", "Tipik FHD ᴮᴱ", "tipiktv.be", "Tipik"},
		{"be-brussels", "VTM 2 HD ᴮᴱ", "vtm2.be", "VTM 2"},
		{"be-brussels", "Club RTL HD ᴮᴱ", "ab3.be", ""},
		{"be-brussels", "BE | Tipik +1", "tipiktv.be", ""},
		{"be-brussels", "NL | VTM 2 HD ᴮᴱ", "vtm2.be", ""},
		{"br-sao-paulo", "BR | Discovery Channel HD", "discoverchannel.br", "Discovery Channel"},
		{"br-sao-paulo", "BR | Discovery Kids", "discoverchannel.br", ""},
		{"ca-toronto", "CAFR - RDS 2 HD", "rds2.ca", "RDS2"},
		{"ca-toronto", "CAFR - RDS 2 HD", "rds2.fr", ""},
		{"ca-toronto", "CAFR - RDS 2 HD", "rds.ca", ""},
		{"co-bogota", "CO | Caracol ᵛᶦᵖ", "caracol.co", "Caracol Televisión"},
		{"it-rome", "IT | RETE 4", "retequattro.it", "Rete 4"},
		{"it-rome", "IT | Rete 4 +1", "retequattro.it", ""},
		{"mx-mexico-city", "MX | Congreso", "canaldelcongreso.mx", "Canal del Congreso"},
		{"mx-mexico-city", "MX | Congreso", "", ""},
		{"mx-mexico-city", "MX | Congreso", "canal22.mx", ""},
		{"pl-warsaw", "PL | TV Puls 2", "tvpuls2.pl", "PULS 2"},
		{"pl-warsaw", "PL | PULS 2", "tvpuls2.pl", "PULS 2"},
		{"pl-warsaw", "PL | TV Puls", "tvpuls2.pl", ""},
		{"pt-lisbon", "PT | Canal Panda", "panda.pt", "Canal Panda"},
		{"pt-lisbon", "PT | Panda Kids", "panda.pt", ""},
		{"uk-london", "UK | CNN HD", "cnn.uk", "CNN International"},
		{"uk-london", "UK | CNN HD", "cnn.us", ""},
		{"uk-london", "UK | CNN HD", "", ""},
		{"uk-london", "UK | CNN en Español", "cnn.uk", ""},
		{"us-nyc", "NY | New York | CW WPIX", "wpix.us", "The CW"},
		{"us-nyc", "NY | New York | CW WPIX", "ktla.us", ""},
		{"us-nyc", "NY | New York | CW WPIX 2", "wpix.us", ""},
	} {
		t.Run(tc.market+"/"+tc.name+"/"+tc.id, func(t *testing.T) {
			l := sourceLabelWithID(tc.name, "", tc.id)
			for _, setup := range [][]channelMatcher{profileMatchers(all, tc.market), all} {
				got := resolveProfileGroups(groupMatchers(setup), l, tc.id, nil)
				if tc.want == "" && len(got) == 0 {
					continue
				}
				if len(got) != 1 || got[0].channel.ProfileID != tc.market || got[0].channel.Name != tc.want {
					var names []string
					for _, c := range got {
						names = append(names, c.channel.ProfileID+"/"+c.channel.Name)
					}
					t.Fatalf("matched %v, want %s/%s", names, tc.market, tc.want)
				}
			}
		})
	}
}

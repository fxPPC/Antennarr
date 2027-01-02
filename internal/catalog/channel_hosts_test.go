package catalog

import (
	"antennarr/internal/ingest"
	"testing"
)

func TestChannelHosts(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.SaveChannel(Channel{Number: "1", Name: "Fixture TV", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := ingest.Parse([]byte(`#EXTM3U
#EXTINF:-1,Fixture TV
https://one.example/live/a/p/1.ts
#EXTINF:-1,Fixture TV
https://one.example:8080/live/b/p/2.ts
#EXTINF:-1,Fixture TV
https://two.example/live/c/p/3.ts
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Import(rows, "fixture"); err != nil {
		t.Fatal(err)
	}
	check := func(profile string, want int) {
		t.Helper()
		counts, e := s.ChannelHosts(t.Context(), profile)
		if e != nil || counts[id] != want {
			t.Fatalf("%q got %v, want %d, %v", profile, counts, want, e)
		}
	}
	exec := func(q string) {
		t.Helper()
		if _, e := s.DB.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	check("primary", 2)
	check("", 2)
	check("other", 0)
	exec("UPDATE streams SET name='Fixture TV UHD' WHERE account_id IN (SELECT id FROM accounts WHERE rate_key='two.example')")
	check("", 1)
	exec("UPDATE output_profiles SET extensions=json_set(extensions,'$.preferred_height',2160) WHERE id='primary'")
	check("", 2)
	exec("UPDATE output_profiles SET extensions=json_set(extensions,'$.preferred_height',1080) WHERE id='primary'")
	check("", 1)
	if err := s.SetUHDAllowed(true); err != nil {
		t.Fatal(err)
	}
	check("", 2)
	exec("UPDATE accounts SET external_connections=connection_limit WHERE rate_key='two.example'")
	check("", 1)
	exec("UPDATE accounts SET external_connections=0,expires=1 WHERE rate_key='two.example'")
	check("", 1)
	exec("UPDATE accounts SET expires=0,state='manually_blocked' WHERE rate_key='two.example'")
	check("", 1)
	exec("UPDATE mappings SET enabled=0")
	check("", 0)
}

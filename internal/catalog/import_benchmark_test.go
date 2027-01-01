package catalog

import (
	"fmt"
	"testing"

	"antennarr/internal/ingest"
)

func benchChannels(b *testing.B, s *Store) {
	b.Helper()
	for i := 0; i < 143; i++ {
		if _, e := s.SaveChannel(Channel{Number: fmt.Sprint(i + 1), Name: fmt.Sprintf("Service %d", i), Region: "US", Enabled: true}); e != nil {
			b.Fatal(e)
		}
	}
}

func benchEntries(b *testing.B, n int) []ingest.Entry {
	out := make([]ingest.Entry, n)
	for i := range out {
		name := fmt.Sprintf("US: Service %d FHD", i%143)
		if i%7 == 0 {
			name = fmt.Sprintf("US: Other Channel %d", i)
		}
		var err error
		out[i], err = ingest.FromURL(fmt.Sprintf("https://fixture.example/live/%d.ts", i), name, "")
		if err != nil {
			b.Fatal(err)
		}
	}
	return out
}

func BenchmarkBulkImport10k(b *testing.B) {
	entries := benchEntries(b, 10000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		s, e := Open(b.TempDir())
		if e != nil {
			b.Fatal(e)
		}
		benchChannels(b, s)
		b.StartTimer()
		if _, e = s.Import(entries, "fixture"); e != nil {
			b.Fatal(e)
		}
		b.StopTimer()
		s.Close()
	}
}

func BenchmarkRelevantEntries10k(b *testing.B) {
	s, e := Open(b.TempDir())
	if e != nil {
		b.Fatal(e)
	}
	defer s.Close()
	benchChannels(b, s)
	entries := benchEntries(b, 10000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, e = s.RelevantEntries(entries); e != nil {
			b.Fatal(e)
		}
	}
}

func BenchmarkMatchOnly10k(b *testing.B) {
	s, e := Open(b.TempDir())
	if e != nil {
		b.Fatal(e)
	}
	defer s.Close()
	benchChannels(b, s)
	channels, err := readChannelMatchers(s.DB)
	if err != nil {
		b.Fatal(err)
	}
	if len(channels) != 143 {
		b.Fatalf("got %d channels, want 143", len(channels))
	}
	matchers := make([]channelMatcher, 0, len(channels))
	for i := range channels {
		matchers = append(matchers, channels[i])
	}
	groups := groupMatchers(matchers)
	labels := make([]sourceLabel, 10000)
	for i := 0; i < 10000; i++ {
		n := fmt.Sprintf("US: Service %d FHD", i%143)
		if i%7 == 0 {
			n = fmt.Sprintf("US: Other Channel %d", i)
		}
		labels[i] = sourceLabelWithID(n, "", "")
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := range labels {
			_ = resolveProfileGroups(groups, labels[j], "", nil)
		}
	}
}

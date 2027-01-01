package ingest

import (
	"fmt"
	"strings"
	"testing"
)

func benchPlaylist(n int) []byte {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "#EXTINF:-1 tvg-id=\"%d.us\" tvg-name=\"US: Service %d FHD\",US: Service %d FHD\nhttp://p.example/live/u/p/%d.ts\n", i, i%143, i%143, i)
	}
	return []byte(b.String())
}

func BenchmarkParseM3U12k(b *testing.B) {
	data := benchPlaylist(12000)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Parse(data); err != nil {
			b.Fatal(err)
		}
	}
}

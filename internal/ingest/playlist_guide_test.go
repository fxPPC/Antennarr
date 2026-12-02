package ingest

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestOperatorPlaylistGuideFollowsFinalPlaylistLocation(t *testing.T) {
	c := &http.Client{Transport: guideTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "lists.example" {
			t.Fatal("guide fetched during import")
		}
		if r.URL.Path == "/initial.m3u" {
			return &http.Response{Request: r, StatusCode: 302, Header: http.Header{"Location": []string{"/folder/subscribed.m3u?secret=onlyhere"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		text := "#EXTM3U x-tvg-url=\"http://127.0.0.1/blocked.xml,epg.xml\"\n#EXTINF:-1 tvg-id=\"s\",Station\nhttps://media.example/live.ts"
		return &http.Response{Request: r, StatusCode: 200, Body: io.NopCloser(strings.NewReader(text))}, nil
	})}
	result, err := (Resolver{Client: c}).ResolveLists(context.Background(), "https://lists.example/initial.m3u")
	if err != nil || len(result.Entries) != 1 || result.Entries[0].GuideURL != "https://lists.example/folder/epg.xml" {
		t.Fatal(err, result.Entries)
	}
}

type guideTransport func(*http.Request) (*http.Response, error)

func (f guideTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

package transfer

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type responder func(*http.Request) (*http.Response, error)

func (f responder) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRolesFollowOpenBodiesAndExcludeUnreadBytes(t *testing.T) {
	meter := New()
	base := responder(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("abcdefghijklm"))}, nil
	})
	ctx, role := WithLiveRole(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://provider.example/secret-path?token=private", nil)
	req.Header.Set("Authorization", "private-value")
	client := &http.Client{Transport: meter.Transport(base, LiveCandidate)}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	read := func(r io.Reader, n int) {
		t.Helper()
		if _, err := io.ReadFull(r, make([]byte, n)); err != nil {
			t.Fatal(err)
		}
	}
	read(resp.Body, 1)
	role.Set(LiveStandby)
	read(resp.Body, 2)
	role.Set(LivePrimary)
	read(resp.Body, 3)
	role.Set(Other)
	read(resp.Body, 1)
	// An access renewal uses its metadata client, even with a live context.
	for _, p := range []Purpose{Catalogue, Guide, Probe, 1234} {
		r, err := meter.Transport(base, p).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		read(r.Body, 2)
		r.Body.Close()
	}
	v := meter.Snapshot()
	if v.TotalBodyBytes != 15 || v.TransportDecodedBytes != 0 || len(v.BodyBytes) != 7 || v.Since <= 0 {
		t.Fatalf("wrong totals: %+v", v)
	}
	for label, want := range map[string]uint64{"live_candidate": 1, "live_standby": 2, "live_primary": 3, "other": 3, "catalogue_access": 2, "guide": 2, "media_probe": 2} {
		if got := v.BodyBytes[label]; got != want {
			t.Errorf("%s: got %d want %d", label, got, want)
		}
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"provider.example", "private", "secret-path", "Authorization", "abcdef"} {
		if bytes.Contains(data, []byte(private)) {
			t.Fatal("snapshot includes private request/response data")
		}
	}
}

func TestTransparentDecompressionAndUnopenedBodies(t *testing.T) {
	plain := bytes.Repeat([]byte("station"), 1024)
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	z.Write(plain)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gzip" {
			w.Header().Set("Content-Encoding", "gzip")
		}
		w.Write(compressed.Bytes())
	}))
	defer srv.Close()
	m := New()
	client := &http.Client{Transport: m.Transport(http.DefaultTransport, Guide)}
	for _, path := range []string{"/gzip", "/file.gz", "/unread"} {
		r, err := client.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if path != "/unread" {
			if _, err = io.Copy(io.Discard, r.Body); err != nil {
				t.Fatal(err)
			}
		}
		r.Body.Close()
	}
	req, _ := http.NewRequest("GET", srv.URL, nil)
	broken := m.Transport(responder(func(*http.Request) (*http.Response, error) { return nil, errors.New("no response") }), Probe)
	if _, err := broken.RoundTrip(req); err == nil {
		t.Fatal("lost transport error")
	}
	v := m.Snapshot()
	if v.TotalBodyBytes != uint64(len(plain)+compressed.Len()) || v.TransportDecodedBytes != uint64(len(plain)) || v.BodyBytes["media_probe"] != 0 {
		t.Fatalf("wrong decoded or encoded accounting: %+v", v)
	}
}

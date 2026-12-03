package admin

import (
	"antennarr/internal/catalog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOutputSearchAPIIsAuthenticatedAndBounded(t *testing.T) {
	s, e := catalog.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	a := API{Store: s}
	mux := http.NewServeMux()
	a.Register(mux, func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Test-Auth") != "yes" {
				http.Error(w, "Denied", 401)
				return
			}
			next(w, r)
		}
	})
	for _, tc := range []struct {
		auth, q string
		code    int
	}{{"", "CNN", 401}, {"yes", "stream:123", 200}, {"yes", "stream:0", 400}, {"yes", strings.Repeat("x", 121), 400}} {
		r := httptest.NewRequest("GET", "/api/output/search?q="+tc.q, nil)
		r.Header.Set("X-Test-Auth", tc.auth)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestAdminInputLimitsBeforeMutation(t *testing.T) {
	a := API{}
	mux := http.NewServeMux()
	a.Register(mux, func(next http.HandlerFunc) http.HandlerFunc { return next })
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/input/accounts?offset=-1", ""},
		{"GET", "/api/input/accounts?offset=2147483648", ""},
		{"GET", "/api/channels?profile_id=" + strings.Repeat("x", 4097), ""},
		{"POST", "/api/mappings", `{"channel_id":"one","stream_id":0,"enabled":true}`},
		{"POST", "/api/import", `{"authorised":true,"text":"` + strings.Repeat("x", 2<<20+1) + `"}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-Antennarr-Request", "1")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", tc.method, w.Code)
		}
	}
}

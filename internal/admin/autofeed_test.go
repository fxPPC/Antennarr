package admin

import (
	"antennarr/internal/autofeed"
	"antennarr/internal/config"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAutofeedAPIKeyRemoval(t *testing.T) {
	root := t.TempDir()
	if _, err := config.Load(root); err != nil {
		t.Fatal(err)
	}
	api := API{Autofeed: autofeed.Open(root, nil)}
	mux := http.NewServeMux()
	api.Register(mux, func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Test-Auth") != "yes" {
				http.Error(w, "Denied", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	})

	const key = "fixture-redlisten-key"
	update := autofeed.SettingsUpdate{AutofeedSettings: api.Autofeed.View().Settings}
	call := func(method string, authenticated, requestHeader bool, wantCode int) autofeed.View {
		t.Helper()
		payload, err := json.Marshal(update)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/api/autofeed", bytes.NewReader(payload))
		if authenticated {
			req.Header.Set("X-Test-Auth", "yes")
		}
		if requestHeader {
			req.Header.Set("X-Antennarr-Request", "1")
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != wantCode {
			t.Fatalf("%s: got %d, want %d: %s", method, res.Code, wantCode, res.Body.String())
		}
		if bytes.Contains(res.Body.Bytes(), []byte(key)) {
			t.Fatal("API response exposed the saved key")
		}
		var view autofeed.View
		if wantCode == http.StatusOK {
			if err := json.Unmarshal(res.Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
		}
		return view
	}

	call(http.MethodGet, false, false, http.StatusUnauthorized)
	update.Enabled, update.Authorised, update.Subreddit = true, true, "fixture"
	call(http.MethodPost, true, true, http.StatusBadRequest)
	update.APIKey = key
	if view := call(http.MethodPost, true, true, http.StatusOK); !view.KeySet || !view.Settings.Enabled {
		t.Fatal("key should be saved and Autofeed enabled")
	}
	update.APIKey = ""
	if view := call(http.MethodPost, true, true, http.StatusOK); !view.KeySet {
		t.Fatal("a blank key field should keep the stored key")
	}
	update.ClearAPIKey = true
	call(http.MethodPost, true, true, http.StatusBadRequest)
	update.Enabled = false
	call(http.MethodPost, true, false, http.StatusForbidden)
	if view := call(http.MethodGet, true, false, http.StatusOK); !view.KeySet || !view.Settings.Enabled {
		t.Fatal("failed removal should preserve the enabled settings and key")
	}
	if view := call(http.MethodPost, true, true, http.StatusOK); view.KeySet || view.Settings.Enabled {
		t.Fatal("key should be removed and Autofeed disabled")
	}
	persisted, err := config.LoadAutofeed(root)
	if err != nil || persisted.APIKey != "" || persisted.Enabled || persisted.Subreddit != "fixture" {
		t.Fatalf("expected removal to persist and preserve the subreddit, load error: %v", err)
	}
}

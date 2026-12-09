package admin

import (
	"antennarr/internal/config"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutofeedModuleLifecycle(t *testing.T) {
	root := t.TempDir()
	if _, err := config.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config", "autofeed.json"), []byte(`{"enabled":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	api := API{DataRoot: root}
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
	call := func(method, body string, auth, header bool, want int) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/autofeed", strings.NewReader(body))
		if auth {
			req.Header.Set("X-Test-Auth", "yes")
		}
		if header {
			req.Header.Set("X-Antennarr-Request", "1")
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s: got %d, want %d: %s", method, res.Code, want, res.Body.String())
		}
	}
	state := func(installed, enabled bool) {
		t.Helper()
		s, err := config.LoadAutofeedModule(root)
		if err != nil || (s.Module != nil) != installed || s.Enabled != enabled {
			t.Fatalf("Unexpected persisted module state: %#v %v", s, err)
		}
	}
	state(false, false)
	call("GET", "", false, false, 401)
	call("GET", "", true, false, 200)
	call("POST", `{"action":"enable","enabled":true}`, true, true, 400)
	const install = `{"action":"install","module":{"schema_version":1,"name":"Demo","provider":"Example","version":"1.0","notices":[{"title":"Maintenance","message":"Synthetic notice"}]}}`
	call("POST", install, true, false, 403)
	call("POST", install, true, true, 200)
	state(true, false)
	call("POST", `{"action":"enable","enabled":true}`, true, true, 200)
	state(true, true)
	call("POST", `{"action":"install","module":{"schema_version":1,"name":"Bad","provider":"Example","version":"1","endpoint":"https://example.invalid"}}`, true, true, 400)
	state(true, true)
	call("POST", install, true, true, 200)
	state(true, false)
	call("POST", `{"action":"remove"}`, true, true, 200)
	state(false, false)
}

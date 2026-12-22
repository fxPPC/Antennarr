package tuner

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"antennarr/internal/admin"
	"antennarr/internal/guide"
)

func TestChannelLogoUploadAndJellyfin(t *testing.T) {
	f, uk := fleetFixture(t)
	f.Template.Admin = &admin.API{Store: f.Store}
	h := f.Template.AdminHandler()
	device := f.Handler(uk.PortOffset)
	api := "/api/channel-logo?profile_id=" + url.QueryEscape(uk.ID) + "&id=uk-test"
	request := func(method, path string, body []byte, auth, write bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if auth {
			r.SetBasicAuth("admin", f.Template.Password)
		}
		if write {
			r.Header.Set("X-Antennarr-Request", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d", method, path, w.Code, want)
		}
		return w
	}
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewGray(image.Rect(0, 0, 3, 4))); err != nil {
		t.Fatal(err)
	}
	before := tunerRequest(device, "GET", "/playlist.m3u").Body.String()
	for _, method := range []string{"GET", "POST", "DELETE"} {
		request(method, api, nil, false, true, 401)
	}
	request("POST", api, original.Bytes(), true, false, 403)
	request("POST", strings.Replace(api, uk.ID, "primary", 1), original.Bytes(), true, true, 404)
	request("POST", api, original.Bytes(), true, true, 200)
	request("DELETE", api, nil, true, false, 403)
	request("HEAD", api, nil, true, true, 200)
	request("HEAD", api, nil, true, false, 200)
	request("POST", api, []byte("<svg/>"), true, true, 400)
	request("POST", api, make([]byte, 2<<20+1), true, true, 413)
	w := request("GET", "/api/channels?profile_id="+uk.ID, nil, true, false, 200)
	var list []struct {
		Revision string `json:"logo_revision"`
		Custom   bool   `json:"logo_custom"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || !list[0].Custom || len(list[0].Revision) != 64 {
		t.Fatal("missing logo metadata", err)
	}
	rev := list[0].Revision
	adminPNG := request("GET", api+"&v="+rev, nil, true, false, 200)
	if !bytes.Equal(adminPNG.Body.Bytes(), original.Bytes()) {
		t.Fatal("unexpected logo")
	}
	request("GET", api+"&v=old", nil, true, false, 404)
	path := "/logos/" + rev + ".png"
	want := "http://172.17.0.8:9200" + path
	playlist := tunerRequest(device, "GET", "/playlist.m3u?download=1").Body.String()
	if !strings.Contains(playlist, ` tvg-logo="`+want+`"`) || strings.Replace(playlist, ` tvg-logo="`+want+`"`, "", 1) != before {
		t.Fatal("logo altered channel or playback identity", playlist)
	}
	var tv struct {
		Channels []xmlChannel `xml:"channel"`
	}
	if err := xml.Unmarshal(tunerRequest(device, "GET", "/guide.xml").Body.Bytes(), &tv); err != nil || len(tv.Channels) != 1 || tv.Channels[0].Icon == nil || tv.Channels[0].Icon.Src != want {
		t.Fatal("wrong XMLTV icon", err)
	}
	for _, other := range []http.Handler{f.PrimaryHandler(), h, f.FallbackHandler()} {
		if got := tunerRequest(other, "GET", path).Code; got != 404 {
			t.Fatalf("cross-listener logo %d", got)
		}
	}
	if got := tunerRequest(device, "GET", path); got.Code != 200 || got.Header().Get("Content-Type") != "image/png" || !bytes.Equal(got.Body.Bytes(), original.Bytes()) {
		t.Fatal("wrong local artwork")
	}
	if got := tunerRequest(device, "HEAD", path); got.Code != 200 || got.Body.Len() != 0 {
		t.Fatal("HEAD returned body")
	}
	f.Template.Guide = sampleSchedule(func(context.Context, string) (map[string][]guide.Programme, error) {
		return nil, guide.ErrGuidesDisabled
	})
	if tunerRequest(device, "GET", "/guide.xml").Code != 404 || tunerRequest(device, "GET", "/playlist.m3u").Body.String() != playlist {
		t.Fatal("logo needs XMLTV")
	}
	if _, err := f.Store.DB.Exec("UPDATE channels SET enabled=0 WHERE id='uk-test'"); err != nil {
		t.Fatal(err)
	}
	if got := tunerRequest(device, "GET", path).Code; got != 404 {
		t.Fatal("disabled channel logo accessible", got)
	}
	if _, err := f.Store.DB.Exec("UPDATE channels SET enabled=1 WHERE id='uk-test'"); err != nil {
		t.Fatal(err)
	}
	request("DELETE", api, nil, true, true, 200)
	if tunerRequest(device, "GET", path).Code != 404 || tunerRequest(device, "GET", "/playlist.m3u").Body.String() != before {
		t.Fatal("logo survived removal")
	}
}

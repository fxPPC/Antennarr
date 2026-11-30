package tuner

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHDHomeRunDeviceIsValidXML(t *testing.T) {
	s := testServer(t)
	s.FriendlyName = "LA & London <TV> · matinée"
	h := s.TunerHandler()
	response := httptest.NewRecorder()
	h.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/device.xml", nil))
	var d struct {
		XMLName xml.Name
		BaseURL string `xml:"URLBase"`
		Major   int    `xml:"specVersion>major"`
		Name    string `xml:"device>friendlyName"`
		ID      string `xml:"device>serialNumber"`
		UDN     string `xml:"device>UDN"`
		Model   string `xml:"device>modelName"`
	}
	body := response.Body.String()
	if !strings.HasPrefix(body, "<?xml ") {
		t.Fatalf("invalid XML declaration: %.48s", body)
	}
	if err := xml.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if d.XMLName.Space != "urn:schemas-upnp-org:device-1-0" || d.XMLName.Local != "root" || d.Name != s.FriendlyName || d.BaseURL != s.BaseURL+"/" || d.ID != s.Config.DeviceID || d.UDN != "uuid:"+d.ID || d.Major != 1 || d.Model != "HDHomeRun" {
		t.Fatalf("unexpected device %+v", d)
	}
	head := httptest.NewRecorder()
	h.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/device.xml", nil))
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Type") != response.Header().Get("Content-Type") {
		t.Fatal("inconsistent device HEAD response")
	}
}

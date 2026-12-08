package autofeed

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestRedlistenNewestEligibleURL(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	first := "https://first.example/list?mode=a#secret"
	second := "https://second.example/list"
	var requested []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/r/fixture/new" || r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("incorrect Redlisten request")
		}
		type entry map[string]any
		post := func(age time.Duration, fields entry) entry {
			fields["created_utc"] = now.Add(-age).Unix()
			return entry{"kind": "t3", "data": fields}
		}
		after := r.URL.Query().Get("after")
		requested = append(requested, after)
		cursor := ""
		children := []entry{}
		switch after {
		case "":
			cursor = "page-two"
			children = append(children,
				post(time.Hour, entry{"selftext": "Look at " + first}),
				post(2*time.Hour, entry{"selftext": first, "removed": true}),
				post(3*time.Hour, entry{"selftext": first + "\n" + second}),
				post(4*time.Hour, entry{"title": "List", "is_self": true, "url": "https://reddit.com/r/fixture/comments/one"}),
				post(5*time.Hour, entry{"selftext": base64.RawURLEncoding.EncodeToString([]byte(first))}),
			)
		case "page-two":
			children = append(children,
				post(6*time.Hour, entry{"selftext": first}),
				post(7*time.Hour, entry{"url": second}),
				post(11*24*time.Hour, entry{"title": "https://too-old.example/list", "is_self": true}),
			)
		default:
			t.Error("unexpected pagination cursor")
		}
		json.NewEncoder(w).Encode(entry{"data": entry{"after": cursor, "children": children}})
	}))
	defer server.Close()
	feed := redlisten{server.Client(), server.URL}
	used := map[string]bool{}
	for _, want := range []string{first, second, ""} {
		got, err := feed.find(context.Background(), "fixture", "fixture-secret", now.Add(-10*24*time.Hour), func(value string) (bool, error) {
			return used[value], nil
		})
		if err != nil || got.url != want {
			t.Fatalf("candidate = %q, error = %v, want %q", got.url, err, want)
		}
		used[got.url] = true
	}
	if want := []string{"", "", "page-two", "", "page-two"}; !reflect.DeepEqual(requested, want) {
		t.Fatalf("requested %v, want %v", requested, want)
	}
}

func TestRedlistenSafeErrorsAndBackoff(t *testing.T) {
	for _, code := range []int{401, 403, 429, 502, 200} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(code)
				fmt.Fprint(w, "unexpected payload with fixture-secret")
			}))
			defer server.Close()
			feed := redlisten{server.Client(), server.URL}
			_, err := feed.find(context.Background(), "fixture", "fixture-secret", time.Now(), nil)
			var result *feedError
			if !errors.As(err, &result) || result.auth != (code == 401 || code == 403) {
				t.Fatalf("unexpected error: %v", err)
			}
			if (code == 429 || code == 502) && result.retry != 2*time.Minute {
				t.Fatalf("retry = %s", result.retry)
			}
		})
	}
}

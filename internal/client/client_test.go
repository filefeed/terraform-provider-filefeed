package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/filefeed/terraform-provider-filefeed/internal/client"
	"github.com/filefeed/terraform-provider-filefeed/internal/standin"
)

func newClient(t *testing.T, url string) *client.Client {
	t.Helper()
	c, err := client.New(url, standin.APIKey, "test/1")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNew(t *testing.T) {
	cases := map[string]struct {
		url, key string
		ok       bool
	}{
		"production":             {client.DefaultBaseURL, "k", true},
		"local":                  {"http://localhost:8080", "k", true},
		"local address":          {"http://127.0.0.1:8080/", "k", true},
		"clear text":             {"http://api.sftpsync.io", "k", false},
		"clear text, look-alike": {"http://localhost.example.com", "k", false},
		"no scheme":              {"api.sftpsync.io", "k", false},
		"other scheme":           {"ftp://api.sftpsync.io", "k", false},
		"with a user":            {"https://a:b@api.sftpsync.io", "k", false},
		"with a query":           {"https://api.sftpsync.io?x=1", "k", false},
		"no key":                 {client.DefaultBaseURL, "", false},
		"key with a line break":  {client.DefaultBaseURL, "k\n", false},
	}
	for name, test := range cases {
		if _, err := client.New(test.url, test.key, "test"); (err == nil) != test.ok {
			t.Errorf("%s: got %v, want ok %v", name, err, test.ok)
		}
	}
}

func TestHeaders(t *testing.T) {
	s := standin.New()
	defer s.Close()
	if _, err := newClient(t, s.URL+"/").GetAccount(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := s.Requests(http.MethodGet, "/account")[0].Header
	for name, want := range map[string]string{"X-Api-Key": standin.APIKey, "Filefeed-Version": "2026-05-25", "User-Agent": "test/1"} {
		if got.Get(name) != want {
			t.Errorf("%s: got %q, want %q", name, got.Get(name), want)
		}
	}
}

func TestRetry(t *testing.T) {
	limited := map[string]string{"Retry-After-Short": "1"}
	cases := map[string]struct {
		method string
		status int
		header map[string]string
		calls  int
		ok     bool
	}{
		"a limited read":    {http.MethodGet, 429, limited, 2, true},
		"a limited change":  {http.MethodPost, 429, limited, 2, true},
		"a gateway, read":   {http.MethodGet, 502, nil, 2, true},
		"a gateway, change": {http.MethodPost, 502, nil, 1, false},
		"a server error":    {http.MethodGet, 500, nil, 1, false},
		"a refusal":         {http.MethodGet, 403, nil, 1, false},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := standin.New()
			defer s.Close()
			s.Fail(test.method, "/webhooks", test.status, test.header, `{"message":"no"}`)
			c := newClient(t, s.URL)
			started := time.Now()
			var err error
			if test.method == http.MethodGet {
				_, err = c.GetWebhook(t.Context(), "x")
				if client.IsNotFound(err) {
					err = nil // the second answer of the stand-in
				}
			} else {
				_, err = c.CreateWebhook(t.Context(), client.WebhookBody{Name: "abc", URL: "https://example.com"})
			}
			if (err == nil) != test.ok {
				t.Errorf("got %v, want ok %v", err, test.ok)
			}
			if got := len(s.Requests(test.method, "/webhooks")); got != test.calls {
				t.Errorf("got %d calls, want %d", got, test.calls)
			}
			if test.calls == 2 && time.Since(started) < 900*time.Millisecond {
				t.Error("the second call did not wait")
			}
		})
	}
}

func TestRetryStopsWithTheContext(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "50")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := newClient(t, server.URL).GetAccount(ctx); err == nil || time.Since(started) > 5*time.Second {
		t.Errorf("got %v after %s", err, time.Since(started))
	}
}

// The API key must not follow a redirect to another host.
func TestRedirectIsNotFollowed(t *testing.T) {
	var leaked bool
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) { leaked = true }))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer server.Close()
	if _, err := newClient(t, server.URL).GetAccount(t.Context()); err == nil {
		t.Error("a redirect must be an error")
	}
	if leaked {
		t.Error("the redirect was followed")
	}
}

func TestErrorText(t *testing.T) {
	s := standin.New()
	defer s.Close()
	c := newClient(t, s.URL)
	cases := map[string]string{
		`{"message":"one","code":"PLAN_LIMIT_REACHED"}`: "answered 400: one (code PLAN_LIMIT_REACHED)",
		`{"message":["one","two"]}`:                     "answered 400: one; two",
		`<html>`:                                        "answered 400: Bad Request",
	}
	for body, want := range cases {
		s.Fail(http.MethodGet, "/account", 400, nil, body)
		_, err := c.GetAccount(t.Context())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
		if err != nil && strings.Contains(err.Error(), standin.APIKey) {
			t.Error("the API key is in the error")
		}
	}
}

func TestIDsStayInTheirRoute(t *testing.T) {
	s := standin.New()
	defer s.Close()
	c := newClient(t, s.URL)
	for _, id := range []string{"", ".", ".."} {
		if _, err := c.GetConnection(t.Context(), id); err == nil || client.IsNotFound(err) {
			t.Errorf("id %q: got %v, want a refusal before the call", id, err)
		}
	}
	if calls := len(s.Requests(http.MethodGet, "/")); calls != 0 {
		t.Errorf("got %d calls, want none", calls)
	}
	// A slash in an id is part of the id, not a step in the path.
	if err := c.DeleteConnection(t.Context(), "a/../../webhooks/b"); !client.IsNotFound(err) {
		t.Errorf("got %v, want 404", err)
	}
}

func TestStringList(t *testing.T) {
	cases := map[string]int{`null`: 0, `""`: 0, `"[]"`: 0, `[]`: 0, `["a","b"]`: 2, `"[\"a\",\"b\"]"`: 2}
	for raw, want := range cases {
		var list client.StringList
		if err := json.Unmarshal([]byte(raw), &list); err != nil || len(list) != want {
			t.Errorf("%s: got %v %v, want %d entries", raw, list, err, want)
		}
	}
	var list client.StringList
	if json.Unmarshal([]byte(`"10.0.0.1"`), &list) == nil {
		t.Error("a text that is no list must be an error: to read it as empty would say that every address is allowed")
	}
}

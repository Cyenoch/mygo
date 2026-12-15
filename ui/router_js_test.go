//go:build js

package ui

import (
	"syscall/js"
	"testing"
)

func TestRouterBrowserLocation(t *testing.T) {
	u := js.Global().Get("URL").New("https://example.com/app/auth/callback?code=a%2Bb&state=ok#/notes/42")
	r := NewRouter("/")
	r.Replace(r.browserLocation(u))
	if r.Location() != "/notes/42" || r.browserURL() != "#/notes/42" {
		t.Fatalf("fragment: %q at %q", r.Location(), r.browserURL())
	}
	r.HistoryMode, r.BasePath = HistoryPath, "app/"
	r.Replace(r.browserLocation(u))
	if r.Path() != "/auth/callback" || r.Query("code") != "a+b" || r.Query("state") != "ok" {
		t.Fatalf("callback: %q", r.Location())
	}
	r.Push("edit")
	r.Push("?tab=2")
	if got := r.browserURL(); got != "/app/auth/edit?tab=2" {
		t.Errorf("relative navigation: %q", got)
	}
	r.Back()
	r.Back()
	if got := r.browserURL(); got != "/app/auth/callback?code=a%2Bb&state=ok" {
		t.Errorf("back: %q", got)
	}
}

func TestRouterBrowserQuery(t *testing.T) {
	r := NewRouter("/start")
	r.HistoryMode = HistoryPath
	r.Push("/search?name=O'Reilly&code=a%2Bb%26c&title=Go UI")
	u := js.Global().Get("URL").New(r.browserURL(), "https://example.com")
	r.Push("/more")
	h := tabHistory{r: r}
	h.popped(js.ValueOf(map[string]any{stateKey: 1}), r.browserLocation(u))
	if r.Query("name") != "O'Reilly" || r.Query("code") != "a+b&c" || r.Query("title") != "Go UI" {
		t.Fatalf("search after browser back: %q", r.Location())
	}
	r.Back()
	if r.Location() != "/start" {
		t.Errorf("router back after browser back: %q", r.Location())
	}
}

func TestRouterBasePath(t *testing.T) {
	for _, tc := range []struct{ base, path, want string }{
		{"", "/notes/a%2Fb", "/notes/a%2Fb"},
		{"/", "/notes", "/notes"},
		{"/app/", "/app", "/"},
		{"app", "/app/", "/"},
		{"/app", "/apple/42", "/apple/42"},
		{"/app", "/%61pp/auth/callback", "/auth/callback"},
		{"/app", "/%61pp/notes/a%2fb", "/notes/a%2Fb"},
		{"my app", "/my%20app/42", "/42"},
	} {
		r := &Router{HistoryMode: HistoryPath, BasePath: tc.base}
		u := js.Global().Get("URL").New("https://example.com" + tc.path + "?q=1")
		if got := r.browserLocation(u); got != tc.want+"?q=1" {
			t.Errorf("base %q, path %q: got %q", tc.base, tc.path, got)
		}
	}
}

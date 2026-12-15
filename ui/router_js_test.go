//go:build js

package ui

import (
	"fmt"
	"math/rand/v2"
	"slices"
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
	fb, r, h := routerInBrowserMode(t, HistoryPath, "", "/start")
	r.Push("/search?name=O'Reilly&code=a%2Bb%26c&title=Go UI")
	u := js.Global().Get("URL").New(r.browserURL(), "https://example.com")
	r.Push("/more")
	fb.visit(h, -1)
	if got := r.browserLocation(u); got != r.Location() {
		t.Fatalf("browserLocation %q != router location %q", got, r.Location())
	}
	if r.Query("name") != "O'Reilly" || r.Query("code") != "a+b&c" || r.Query("title") != "Go UI" {
		t.Fatalf("search after browser back: %q", r.Location())
	}
	r.Back()
	fb.settle(h)
	inStep(t, fb, r, h)
	if r.Location() != "/start" {
		t.Errorf("router back after browser back: %q", r.Location())
	}
}

// A query the browser escapes is still the entry's as the browser goes back
// to it in the fragment too.
func TestRouterBrowserFragmentQuery(t *testing.T) {
	fb, r, h := routerInBrowserMode(t, HistoryHash, "", "/start")
	r.Push("/search?name=O'Reilly&title=Go UI")
	u := js.Global().Get("URL").New(r.browserURL(), "https://example.com")
	r.Push("/more")
	fb.visit(h, -1)
	if got := r.browserLocation(u); got != r.Location() {
		t.Fatalf("browserLocation %q != router location %q", got, r.Location())
	}
	if r.Query("name") != "O'Reilly" || r.Query("title") != "Go UI" || !r.CanGoBack() || !r.CanGoForward() {
		t.Fatalf("after browser back: %q, back %v, forward %v", r.Location(), r.CanGoBack(), r.CanGoForward())
	}
}

// The app opened at its root shows the router's own first page, as without
// a fragment, and "/" where the router went there itself.
func TestRouterBrowserFirstLocation(t *testing.T) {
	entry := js.ValueOf(map[string]any{stateKey: 3})
	for _, tc := range []struct {
		url   string
		state js.Value
		want  string
	}{
		{"/app/", js.Null(), "/notes"},
		{"/app", js.Null(), "/notes"},
		{"/app/", entry, "/"},
		{"/app/?code=1", js.Null(), "/?code=1"},
		{"/app/settings", js.Null(), "/settings"},
	} {
		r := NewRouter("/notes")
		r.HistoryMode, r.BasePath = HistoryPath, "/app"
		u := js.Global().Get("URL").New(tc.url, "https://example.com")
		if got := r.firstLocation(u, tc.state); got != tc.want {
			t.Errorf("at %s: got %q, want %q", tc.url, got, tc.want)
		}
	}
	r := NewRouter("/notes")
	if got := r.firstLocation(js.Global().Get("URL").New("https://example.com/app/"), js.Null()); got != "" {
		t.Errorf("without a fragment: got %q", got)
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

// A browser's history in memory, whose go waits for settle, as browsers go
// through theirs later.
type fakeBrowserEntry struct {
	state any
	url   string
}

type fakeBrowser struct {
	entries []fakeBrowserEntry
	at      int
	goCalls []int
	// max is how many entries it keeps, 0 for all.
	max       int
	pendingGo []int
	// later is what waits for it to stand still.
	later func()
}

func normalizeFakeURL(raw, base string) string {
	u := js.Global().Get("URL").New(raw, "https://example.com"+base)
	return u.Get("pathname").String() + u.Get("search").String() + u.Get("hash").String()
}

func installFakeBrowser(t *testing.T, initialURL string) *fakeBrowser {
	t.Helper()
	fb := &fakeBrowser{
		entries: []fakeBrowserEntry{{state: js.Null(), url: normalizeFakeURL(initialURL, "/")}},
	}
	g := js.Global()
	prevHistory := g.Get("history")
	prevLocation := g.Get("location")
	prevTop := g.Get("top")
	prevSelf := g.Get("self")
	prevAddListener := g.Get("addEventListener")

	loc := g.Get("Object").New()
	hist := g.Get("Object").New()
	addFn := js.FuncOf(func(js.Value, []js.Value) any { return nil })

	syncBrowser := func() {
		cur := fb.entries[fb.at]
		u := g.Get("URL").New(cur.url, "https://example.com")
		loc.Set("pathname", u.Get("pathname"))
		loc.Set("search", u.Get("search"))
		loc.Set("hash", u.Get("hash"))
		hist.Set("state", cur.state)
		hist.Set("length", len(fb.entries))
	}
	syncBrowser()

	var pushFn, repFn, goFn js.Func
	pushFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		st, u := args[0], normalizeFakeURL(args[2].String(), fb.entries[fb.at].url)
		fb.entries = append(fb.entries[:fb.at+1], fakeBrowserEntry{state: st, url: u})
		if n := len(fb.entries) - fb.max; fb.max > 0 && n > 0 {
			fb.entries = fb.entries[n:]
		}
		fb.at = len(fb.entries) - 1
		syncBrowser()
		return nil
	})
	repFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		st, u := args[0], normalizeFakeURL(args[2].String(), fb.entries[fb.at].url)
		fb.entries[fb.at] = fakeBrowserEntry{state: st, url: u}
		syncBrowser()
		return nil
	})
	goFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		d := args[0].Int()
		fb.goCalls = append(fb.goCalls, d)
		fb.pendingGo = append(fb.pendingGo, d)
		return nil
	})

	hist.Set("pushState", pushFn)
	hist.Set("replaceState", repFn)
	hist.Set("go", goFn)
	g.Set("history", hist)
	g.Set("location", loc)
	g.Set("top", g)
	g.Set("self", g)
	g.Set("addEventListener", addFn)

	t.Cleanup(func() {
		g.Set("history", prevHistory)
		g.Set("location", prevLocation)
		g.Set("top", prevTop)
		g.Set("self", prevSelf)
		g.Set("addEventListener", prevAddListener)
		addFn.Release()
		pushFn.Release()
		repFn.Release()
		goFn.Release()
	})
	return fb
}

// goTo goes d entries on, as the browser's buttons do, and tells h.
func (fb *fakeBrowser) goTo(h *tabHistory, d int) {
	at := fb.at + d
	if d == 0 || at < 0 || at >= len(fb.entries) {
		return
	}
	fb.at, fb.later = at, nil
	cur := fb.entries[at]
	u := js.Global().Get("URL").New(cur.url, "https://example.com")
	loc := js.Global().Get("location")
	loc.Set("pathname", u.Get("pathname"))
	loc.Set("search", u.Get("search"))
	loc.Set("hash", u.Get("hash"))
	js.Global().Get("history").Set("state", cur.state)
	h.popped(historyState(), h.r.browserLocation(loc))
}

// settle has the browser go where it was asked to.
func (fb *fakeBrowser) settle(h *tabHistory) {
	for i := 0; len(fb.pendingGo) > 0 || fb.later != nil; i++ {
		if i > 1000 {
			panic(fmt.Sprintf("goes on forever: %v, at %d of %v", fb.goCalls[len(fb.goCalls)-10:], fb.at, fb.entries))
		}
		if len(fb.pendingGo) == 0 {
			fn := fb.later
			fb.later = nil
			fn()
			continue
		}
		d := fb.pendingGo[0]
		fb.pendingGo = fb.pendingGo[1:]
		fb.goTo(h, d)
	}
}

// visit is goTo, settled.
func (fb *fakeBrowser) visit(h *tabHistory, d int) {
	fb.goTo(h, d)
	fb.settle(h)
}

// typed goes to a location typed into the address bar.
func (fb *fakeBrowser) typed(h *tabHistory, loc string) {
	u := normalizeFakeURL(h.r.browserURLFor(loc), fb.entries[fb.at].url)
	fb.entries = append(fb.entries[:fb.at+1], fakeBrowserEntry{state: js.Null(), url: u})
	js.Global().Get("history").Set("length", len(fb.entries))
	fb.goTo(h, 1)
}

func routerInBrowserMode(t *testing.T, mode HistoryMode, basePath string, locs ...string) (*fakeBrowser, *Router, *tabHistory) {
	t.Helper()
	r := NewRouter(locs[0])
	r.HistoryMode, r.BasePath = mode, basePath
	fb := installFakeBrowser(t, r.browserURLFor(locs[0]))
	h := &tabHistory{r: r, later: func(fn func()) { fb.later = fn }}
	prev := browserHistory
	browserHistory = h
	t.Cleanup(func() {
		browserHistory = prev
		if !h.popstate.IsUndefined() {
			h.popstate.Release()
		}
	})
	h.sync()
	for _, loc := range locs[1:] {
		r.Push(loc)
	}
	return fb, r, h
}

// routerInBrowser returns a router that went to locs, following a browser.
func routerInBrowser(t *testing.T, locs ...string) (*fakeBrowser, *Router, *tabHistory) {
	t.Helper()
	return routerInBrowserMode(t, HistoryHash, "", locs...)
}

// reload has a new router follow the browser where it is.
func (fb *fakeBrowser) reload(h *tabHistory) *Router {
	r := NewRouter("/")
	r.HistoryMode, r.BasePath = h.r.HistoryMode, h.r.BasePath
	state := historyState()
	if loc := r.firstLocation(js.Global().Get("location"), state); loc != "" {
		r.Replace(loc)
	}
	n, _ := entryNumber(state)
	r.base = max(0, n-r.at)
	*h = tabHistory{
		r:              r,
		at:             n,
		last:           n,
		later:          h.later,
		mayHaveForward: js.Global().Get("history").Get("length").Int() > 1,
	}
	h.sync()
	return r
}

// inStep fails unless the browser shows the router's page and has its
// history.
func inStep(t *testing.T, fb *fakeBrowser, r *Router, h *tabHistory) {
	t.Helper()
	var urls, locs []string
	for _, e := range fb.entries {
		urls = append(urls, e.url)
	}
	for _, e := range r.entries {
		locs = append(locs, normalizeFakeURL(r.browserURLFor(e.loc), "/"))
	}
	n, ok := entryNumber(historyState())
	first := fb.at - r.at
	if !ok || n != r.base+r.at || h.going || len(fb.pendingGo) > 0 || first < 0 || first+len(locs) > len(urls) ||
		!slices.Equal(urls[first:first+len(locs)], locs) {
		t.Fatalf("browser at %d of %q, entry %d; router at %d of %q, from %d; going %v", fb.at, urls, n, r.at, locs, r.base, h.going)
	}
}

func TestRouterJSFollows(t *testing.T) {
	fb, r, h := routerInBrowser(t, "/a", "/b", "/c")
	inStep(t, fb, r, h)
	if len(fb.goCalls) != 0 {
		t.Fatalf("pushing went %v", fb.goCalls)
	}
	// What follows going back waits for the browser.
	r.Back()
	r.Back()
	r.Push("/x")
	fb.settle(h)
	inStep(t, fb, r, h)
	if len(fb.entries) != 2 || r.Location() != "/x" {
		t.Fatalf("at %s, %d entries in the browser; want /x, 2", r.Location(), len(fb.entries))
	}
	r.Back()
	r.Replace("/y")
	fb.settle(h)
	inStep(t, fb, r, h)
	fb.typed(h, "/typed")
	inStep(t, fb, r, h)
	if r.Location() != "/typed" || !r.CanGoBack() || r.CanGoForward() {
		t.Fatalf("at %s", r.Location())
	}
	// The browser's entries come back after a reload, the same location
	// twice too.
	r.Push("/z")
	r.Push("/typed")
	fb.visit(h, -1)
	r = fb.reload(h)
	for _, go_ := range []int{1, -1, -1, 1, 1, -3, 3} {
		fb.visit(h, go_)
		inStep(t, fb, r, h)
	}
	if r.Location() != "/typed" {
		t.Fatalf("at %s", r.Location())
	}
	fb.typed(h, "/bad%zz")
	fb.settle(h)
	inStep(t, fb, r, h)
}

func TestRouterJSBeforeNavigate(t *testing.T) {
	fb, r, h := routerInBrowser(t, "/a", "/b", "/c")
	var asked []NavigationEvent
	ok := false
	guard := func(ev NavigationEvent) bool { asked = append(asked, ev); return ok }
	r.BeforeNavigate = guard
	expect := func(what, at string, want ...NavigationEvent) {
		t.Helper()
		fb.settle(h)
		inStep(t, fb, r, h)
		if r.Location() != at || !slices.Equal(asked, want) {
			t.Fatalf("%s: at %s, asked %+v; want %s, %+v", what, r.Location(), asked, at, want)
		}
		asked = nil
	}
	fb.goTo(h, -2)
	expect("back", "/c", NavigationEvent{"/c", "/a", NavigateBack})
	fb.typed(h, "/typed")
	expect("typed", "/c", NavigationEvent{"/c", "/typed", NavigatePush})
	fb.goTo(h, 1) // the one typed, which the browser still has
	expect("typed again", "/c", NavigationEvent{"/c", "/typed", NavigateForward})
	ok = true
	fb.goTo(h, -1)
	expect("back, allowed", "/b", NavigationEvent{"/c", "/b", NavigateBack})
	ok = false
	fb.typed(h, "/typed") // dropping /c in the browser, not in the router
	expect("typed in the middle", "/b", NavigationEvent{"/b", "/typed", NavigatePush})
	if !r.CanGoForward() {
		t.Fatal("no page after")
	}
	r = fb.reload(h)
	r.BeforeNavigate = guard
	fb.goTo(h, -1)
	expect("back after a reload", "/b", NavigationEvent{"/b", "/a", NavigateBack})
	fb.goTo(h, 1)
	expect("forward after a reload", "/b", NavigationEvent{"/b", "/c", NavigateForward})
	r.BeforeNavigate = func(NavigationEvent) bool { r.Replace("/login"); return false }
	fb.goTo(h, -1)
	expect("redirected", "/login")
	r.BeforeNavigate = func(NavigationEvent) bool { r.Push("/next"); return false }
	fb.goTo(h, 1)
	expect("redirected forward", "/next")
	if fb.at != len(fb.entries)-1 {
		t.Fatalf("the browser still has entries after the one pushed: %v", fb.entries)
	}
}

func TestRouterJSPathBeforeNavigate(t *testing.T) {
	// Opening at BasePath root uses NewRouter's page without asking BeforeNavigate,
	// whereas opening at a sub-route asks BeforeNavigate as NavigateReplace.
	claimWithURL := func(t *testing.T, initialURL, start string, guard func(*Router, NavigationEvent) bool) (*fakeBrowser, *Router, *tabHistory) {
		t.Helper()
		fb := installFakeBrowser(t, initialURL)
		r := NewRouter(start)
		r.HistoryMode, r.BasePath = HistoryPath, "/app/"
		if guard != nil {
			r.BeforeNavigate = func(ev NavigationEvent) bool { return guard(r, ev) }
		}
		h := &tabHistory{}
		prev := browserHistory
		browserHistory = h
		t.Cleanup(func() {
			browserHistory = prev
			if !h.popstate.IsUndefined() {
				h.popstate.Release()
			}
		})
		w := &windowHost{}
		e := &engine{host: w}
		h.claim(r, e)
		h.later = func(fn func()) { fb.later = fn }
		return fb, r, h
	}

	var rootCalls int
	fb, r, h := claimWithURL(t, "/app/", "/notes", func(*Router, NavigationEvent) bool {
		rootCalls++
		return true
	})
	fb.settle(h)
	inStep(t, fb, r, h)
	if rootCalls != 0 || r.Location() != "/notes" || fb.entries[0].url != "/app/notes" {
		t.Fatalf("open root: calls=%d loc=%q url=%q", rootCalls, r.Location(), fb.entries[0].url)
	}

	var openEvents []NavigationEvent
	fb, r, h = claimWithURL(t, "/app/admin?tab=users", "/notes", func(rt *Router, ev NavigationEvent) bool {
		openEvents = append(openEvents, ev)
		rt.Push("/login")
		return false
	})
	fb.settle(h)
	inStep(t, fb, r, h)
	if !slices.Equal(openEvents, []NavigationEvent{{"/notes", "/admin?tab=users", NavigateReplace}}) {
		t.Fatalf("open sub-route events: %+v", openEvents)
	}
	if r.Location() != "/login" || fb.entries[fb.at].url != "/app/login" || len(fb.entries) != 2 {
		t.Fatalf("open sub-route redirect: loc=%q entries=%v", r.Location(), fb.entries)
	}

	// Browser history traversal under HistoryPath + BasePath + escaped query + reload.
	fb, r, h = routerInBrowserMode(t, HistoryPath, "/app", "/start")
	r.Push("/search?name=O'Reilly&code=a%2Bb%26c&title=Go UI")
	r.Push("/more")
	var asked []NavigationEvent
	allow := false
	guard := func(ev NavigationEvent) bool { asked = append(asked, ev); return allow }
	r.BeforeNavigate = guard
	expect := func(what, at, wantURL string, want ...NavigationEvent) {
		t.Helper()
		fb.settle(h)
		inStep(t, fb, r, h)
		if r.Location() != at || fb.entries[fb.at].url != wantURL || !slices.Equal(asked, want) {
			t.Fatalf("%s: at %q (%q), asked %+v; want %q (%q), %+v",
				what, r.Location(), fb.entries[fb.at].url, asked, at, wantURL, want)
		}
		asked = nil
	}

	wantSearch := "/search?name=O%27Reilly&code=a%2Bb%26c&title=Go%20UI"
	fb.goTo(h, -1)
	expect("blocked query back", "/more", "/app/more", NavigationEvent{"/more", wantSearch, NavigateBack})
	allow = true
	fb.goTo(h, -1)
	expect("allowed query back", wantSearch, "/app"+wantSearch, NavigationEvent{"/more", wantSearch, NavigateBack})
	if r.Query("name") != "O'Reilly" || r.Query("code") != "a+b&c" || r.Query("title") != "Go UI" {
		t.Fatalf("query params after back: %q", r.Location())
	}
	allow = false
	fb.typed(h, "/typed?tab=2")
	expect("blocked typed", wantSearch, "/app"+wantSearch, NavigationEvent{wantSearch, "/typed?tab=2", NavigatePush})
	r = fb.reload(h)
	r.BeforeNavigate = guard
	fb.goTo(h, -1)
	expect("blocked back after reload", wantSearch, "/app"+wantSearch, NavigationEvent{wantSearch, "/start", NavigateBack})
	allow = true
	fb.goTo(h, 1)
	expect("allowed forward after reload", "/more", "/app/more", NavigationEvent{wantSearch, "/more", NavigateForward})

	// Reloading at "/" (when state is numbered) asks BeforeNavigate for "/".
	fbReload := installFakeBrowser(t, "/app/")
	fbReload.entries[0].state = js.ValueOf(map[string]any{stateKey: 3})
	js.Global().Get("history").Set("state", fbReload.entries[0].state)
	var reloadEvents []NavigationEvent
	rReload := NewRouter("/notes")
	rReload.HistoryMode, rReload.BasePath = HistoryPath, "/app/"
	rReload.BeforeNavigate = func(ev NavigationEvent) bool {
		reloadEvents = append(reloadEvents, ev)
		return false
	}
	hReload := &tabHistory{}
	prev := browserHistory
	browserHistory = hReload
	t.Cleanup(func() {
		browserHistory = prev
		if !hReload.popstate.IsUndefined() {
			hReload.popstate.Release()
		}
	})
	hReload.claim(rReload, &engine{host: &windowHost{}})
	if !slices.Equal(reloadEvents, []NavigationEvent{{"/notes", "/", NavigateReplace}}) {
		t.Fatalf("reload at root events: %+v", reloadEvents)
	}
	if rReload.Location() != "/notes" || fbReload.entries[0].url != "/app/notes" {
		t.Fatalf("reload at root vetoed: loc=%q url=%q", rReload.Location(), fbReload.entries[0].url)
	}

	// Opening at root with an apostrophe in NewRouter's query normalizes under
	// HistoryPath before comparing or calling BeforeNavigate.
	fbQuery, rQuery, hQuery := claimWithURL(t, "/app/", "/notes?name=O'Reilly&title=Go UI", func(_ *Router, ev NavigationEvent) bool {
		t.Fatalf("unexpected guard call on NewRouter page: %+v", ev)
		return false
	})
	fbQuery.settle(hQuery)
	inStep(t, fbQuery, rQuery, hQuery)
	if got := rQuery.browserLocation(js.Global().Get("location")); rQuery.Location() != got || rQuery.Query("name") != "O'Reilly" || rQuery.Query("title") != "Go UI" {
		t.Fatalf("root query mismatch: loc=%q browser=%q", rQuery.Location(), got)
	}

	// Vetoing an opening sub-route keeps the normalized initial entry in sync.
	fbVeto, rVeto, hVeto := claimWithURL(t, "/app/other", "/notes?name=O'Reilly&title=Go UI", func(_ *Router, ev NavigationEvent) bool {
		if ev.From != "/notes?name=O%27Reilly&title=Go%20UI" || ev.To != "/other" || ev.Kind != NavigateReplace {
			t.Fatalf("unexpected veto event: %+v", ev)
		}
		return false
	})
	fbVeto.settle(hVeto)
	inStep(t, fbVeto, rVeto, hVeto)
	if got := rVeto.browserLocation(js.Global().Get("location")); rVeto.Location() != got {
		t.Fatalf("vetoed initial query mismatch: loc=%q browser=%q", rVeto.Location(), got)
	}

	// Reloading at a non-root slot with a Push redirect keeps preceding entries intact.
	fbPush, _, _ := routerInBrowserMode(t, HistoryPath, "/app/", "/first", "/keep", "/admin")
	rPush := NewRouter("/home")
	rPush.HistoryMode, rPush.BasePath = HistoryPath, "/app/"
	rPush.BeforeNavigate = func(ev NavigationEvent) bool {
		if ev.To == "/admin" {
			rPush.Push("/login")
		}
		return true
	}
	hPush := &tabHistory{}
	prevPush := browserHistory
	browserHistory = hPush
	t.Cleanup(func() {
		browserHistory = prevPush
		if !hPush.popstate.IsUndefined() {
			hPush.popstate.Release()
		}
	})
	hPush.claim(rPush, &engine{host: &windowHost{}})
	hPush.later = func(fn func()) { fbPush.later = fn }
	fbPush.settle(hPush)
	inStep(t, fbPush, rPush, hPush)
	if len(fbPush.entries) != 4 || fbPush.entries[0].url != "/app/first" || fbPush.entries[1].url != "/app/keep" ||
		fbPush.entries[2].url != "/app/home" || fbPush.entries[3].url != "/app/login" {
		t.Fatalf("reload push corrupted prior entries: %v", fbPush.entries)
	}
	fbPush.visit(hPush, -1)
	fbPush.visit(hPush, -1)
	if rPush.Location() != "/keep" {
		t.Fatalf("back to preserved entry after reload push: %q", rPush.Location())
	}
	fbPush.visit(hPush, 2)
	inStep(t, fbPush, rPush, hPush)
	if rPush.Location() != "/login" {
		t.Fatalf("forward back to login: %q", rPush.Location())
	}
}

func TestRouterJSHistoryMemory(t *testing.T) {
	fb := installFakeBrowser(t, "/app/initial")
	r1 := NewRouter("/mem")
	r1.HistoryMode = HistoryMemory
	var calls int
	r1.BeforeNavigate = func(NavigationEvent) bool {
		calls++
		return calls > 1
	}
	h := &tabHistory{later: func(fn func()) { fb.later = fn }}
	prev := browserHistory
	browserHistory = h
	t.Cleanup(func() {
		browserHistory = prev
		if !h.popstate.IsUndefined() {
			h.popstate.Release()
		}
	})
	e := &engine{host: &windowHost{}}
	h.claim(r1, e)
	if h.r != nil || fb.entries[0].url != "/app/initial" {
		t.Fatalf("HistoryMemory claimed tab history: h.r=%v entries=%v", h.r, fb.entries)
	}
	r1.Push("/blocked")
	if r1.Location() != "/mem" {
		t.Fatalf("HistoryMemory BeforeNavigate did not block: %q", r1.Location())
	}
	r1.Push("/allowed")
	if r1.Location() != "/allowed" || fb.entries[0].url != "/app/initial" || len(fb.entries) != 1 {
		t.Fatalf("HistoryMemory mutated browser: loc=%q entries=%v", r1.Location(), fb.entries)
	}
	// A subsequent path-mode router can still claim the tab's history.
	r2 := NewRouter("/home")
	r2.HistoryMode, r2.BasePath = HistoryPath, "/app"
	h.claim(r2, e)
	if h.r != r2 || r2.Location() != "/initial" || fb.entries[0].url != "/app/initial" {
		t.Fatalf("second router claim: h.r=%v loc=%q entries=%v", h.r, r2.Location(), fb.entries)
	}
}

// A browser keeping fewer entries than the router stays where it is.
func TestRouterJSShortHistory(t *testing.T) {
	fb, r, h := routerInBrowser(t, "/a")
	fb.max = 5
	for i := range 20 {
		r.Push(fmt.Sprintf("/p%d", i))
	}
	r.Go(-20)
	fb.settle(h)
	if r.Location() != "/a" || r.browserLocation(js.Global().Get("location")) != "/a" || h.going {
		t.Fatalf("router at %s, browser at %s, going %v", r.Location(), r.browserLocation(js.Global().Get("location")), h.going)
	}
	r.Push("/x")
	fb.settle(h)
	if got := r.browserLocation(js.Global().Get("location")); got != "/x" {
		t.Fatalf("browser at %s", got)
	}

	// Step-by-step Back across an evicted slot with full forward history still
	// re-anchors cleanly and allows continued Forward, Back, and Push.
	fb50, r50, h50 := routerInBrowserMode(t, HistoryPath, "/app/", "/0")
	fb50.max = 50
	for i := 1; i <= 50; i++ {
		r50.Push(fmt.Sprintf("/%d", i))
	}
	r50.BeforeNavigate = func(NavigationEvent) bool { return true }
	for range 50 {
		r50.Back()
		fb50.settle(h50)
	}
	if r50.Location() != "/0" || r50.browserLocation(js.Global().Get("location")) != "/0" || h50.going {
		t.Fatalf("after 50 backs: router=%s browser=%s going=%v target=%d",
			r50.Location(), fb50.entries[fb50.at].url, h50.going, h50.to)
	}
	r50.Forward()
	fb50.settle(h50)
	r50.Forward()
	fb50.settle(h50)
	if r50.Location() != "/2" || r50.browserLocation(js.Global().Get("location")) != "/2" {
		t.Fatalf("forward after eviction: router=%s browser=%s", r50.Location(), fb50.entries[fb50.at].url)
	}
	r50.Back()
	fb50.settle(h50)
	r50.Back()
	fb50.settle(h50)
	if r50.Location() != "/0" || r50.browserLocation(js.Global().Get("location")) != "/0" {
		t.Fatalf("back again after eviction: router=%s browser=%s", r50.Location(), fb50.entries[fb50.at].url)
	}
	r50.Push("/end")
	fb50.settle(h50)
	inStep(t, fb50, r50, h50)
	if r50.Location() != "/end" || fb50.entries[fb50.at].url != "/app/end" {
		t.Fatalf("push after eviction: router=%s browser=%s", r50.Location(), fb50.entries[fb50.at].url)
	}

	// Browser Forward after eviction goes to /1 (not /2), and vetoing returns
	// to index 0 (/0), leaving Push("/finish") intact.
	for _, allow := range []bool{true, false} {
		fbF, rF, hF := routerInBrowserMode(t, HistoryPath, "/app/", "/0")
		fbF.max = 50
		for i := 1; i <= 50; i++ {
			rF.Push(fmt.Sprintf("/%d", i))
		}
		for range 50 {
			rF.Back()
			fbF.settle(hF)
		}
		var gotEv []NavigationEvent
		rF.BeforeNavigate = func(ev NavigationEvent) bool {
			gotEv = append(gotEv, ev)
			return allow
		}
		fbF.visit(hF, 1)
		if !slices.Equal(gotEv, []NavigationEvent{{"/0", "/1", NavigateForward}}) {
			t.Fatalf("allow=%v forward guard events: %+v", allow, gotEv)
		}
		wantLoc, wantIdx := "/0", 0
		if allow {
			wantLoc, wantIdx = "/1", 1
		}
		if hF.going || rF.Location() != wantLoc || fbF.at != wantIdx || rF.browserLocation(js.Global().Get("location")) != wantLoc {
			t.Fatalf("allow=%v after forward: idx=%d loc=%q browser=%q going=%v", allow, fbF.at, rF.Location(), fbF.entries[fbF.at].url, hF.going)
		}
		rF.BeforeNavigate = nil
		rF.Push("/finish")
		fbF.settle(hF)
		inStep(t, fbF, rF, hF)
		if fbF.entries[fbF.at].url != "/app/finish" {
			t.Fatalf("allow=%v push after forward: %v", allow, fbF.entries[fbF.at].url)
		}
	}

	// 51 pushes in a 50-entry browser + 51 Back() calls leaves /0 at index 0
	// with no stale forward entries behind it, and supports vetoed/allowed Back
	// after Forward as well as subsequent Push.
	fb51, r51, h51 := routerInBrowserMode(t, HistoryPath, "/app/", "/0")
	fb51.max = 50
	for i := 1; i <= 51; i++ {
		r51.Push(fmt.Sprintf("/%d", i))
	}
	for range 51 {
		r51.Back()
		fb51.settle(h51)
	}
	if fb51.at != 0 || fb51.entries[0].url != "/app/0" || r51.Location() != "/0" {
		t.Fatalf("after 51 backs: at=%d first=%q loc=%q", fb51.at, fb51.entries[0].url, r51.Location())
	}
	fb51.visit(h51, -1) // no-op at index 0; must not navigate forward to /50
	if r51.Location() != "/0" || fb51.at != 0 {
		t.Fatalf("browser back at /0 moved to %q (at=%d)", r51.Location(), fb51.at)
	}
	// Go Forward to /1, veto Back to /0, then allow Back to /0 and Push("/finish").
	fb51.visit(h51, 1)
	if r51.Location() != "/1" {
		t.Fatalf("forward to /1: %q", r51.Location())
	}
	r51.BeforeNavigate = func(NavigationEvent) bool { return false }
	fb51.visit(h51, -1)
	if h51.going || r51.Location() != "/1" || fb51.at != 1 || r51.browserLocation(js.Global().Get("location")) != "/1" {
		t.Fatalf("vetoed back after 51-push eviction: at=%d loc=%q browser=%q going=%v",
			fb51.at, r51.Location(), fb51.entries[fb51.at].url, h51.going)
	}
	r51.BeforeNavigate = nil
	fb51.visit(h51, -1)
	if r51.Location() != "/0" || fb51.at != 0 {
		t.Fatalf("allowed back to /0: at=%d loc=%q", fb51.at, r51.Location())
	}
	r51.Push("/finish")
	fb51.settle(h51)
	inStep(t, fb51, r51, h51)
	if fb51.entries[fb51.at].url != "/app/finish" {
		t.Fatalf("push /finish after 51-push eviction: %q", fb51.entries[fb51.at].url)
	}

	// Large forward jump after eviction re-anchors without deadlocking and
	// handles repeated full-span round-trips in both small and 50-entry browsers.
	for _, tc := range []struct {
		max, pushes int
	}{
		{5, 20},
		{50, 60},
	} {
		fbJ, rJ, hJ := routerInBrowserMode(t, HistoryPath, "/app/", "/0")
		fbJ.max = tc.max
		for i := 1; i <= tc.pushes; i++ {
			rJ.Push(fmt.Sprintf("/%d", i))
		}
		for range 2 {
			rJ.Go(-tc.pushes)
			fbJ.settle(hJ)
			if hJ.going || rJ.Location() != "/0" || fbJ.entries[fbJ.at].url != "/app/0" {
				t.Fatalf("max=%d back jump: loc=%q url=%q going=%v to=%d",
					tc.max, rJ.Location(), fbJ.entries[fbJ.at].url, hJ.going, hJ.to)
			}
			rJ.Go(tc.pushes)
			fbJ.settle(hJ)
			want := fmt.Sprintf("/%d", tc.pushes)
			if hJ.going || rJ.Location() != want || fbJ.entries[fbJ.at].url != "/app"+want {
				t.Fatalf("max=%d forward jump: loc=%q url=%q going=%v to=%d",
					tc.max, rJ.Location(), fbJ.entries[fbJ.at].url, hJ.going, hJ.to)
			}
		}
	}

	// Truncating history after eviction must not lock h.cap to the truncated length.
	for _, branch := range []bool{true, false} {
		fbW, rW, hW := routerInBrowserMode(t, HistoryPath, "/app/", "/0")
		fbW.max = 50
		for i := 1; i <= 51; i++ {
			rW.Push(fmt.Sprintf("/%d", i))
		}
		rW.Go(-49)
		fbW.settle(hW)
		if branch {
			rW.Push("/new")
			fbW.settle(hW)
			rW.Back()
			fbW.settle(hW)
		}
		checkW := func(step string) {
			t.Helper()
			if hW.going || fbW.entries[fbW.at].url != "/app"+rW.Location() {
				t.Fatalf("branch=%v %s: browser[%d of %d]=%q router=%q last=%d cap=%d going=%v to=%d",
					branch, step, fbW.at, len(fbW.entries), fbW.entries[fbW.at].url, rW.Location(), hW.last, hW.cap, hW.going, hW.to)
			}
		}
		checkW("initial")
		rW.Back()
		fbW.settle(hW)
		checkW("back1")
		rW.Back()
		fbW.settle(hW)
		checkW("back2")
		rW.Push("/finish")
		fbW.settle(hW)
		checkW("finish")
	}

	// Multi-jump round trips across a 50-entry browser stay synchronized.
	fbM, rM, hM := routerInBrowserMode(t, HistoryPath, "/app/", "/0")
	fbM.max = 50
	for i := 1; i <= 99; i++ {
		rM.Push(fmt.Sprintf("/%d", i))
	}
	for _, delta := range []int{-99, 99, -75, 75, -99, 79, -74} {
		rM.Go(delta)
		fbM.settle(hM)
		if hM.going || fbM.entries[fbM.at].url != "/app"+rM.Location() {
			t.Fatalf("delta=%d browser[%d of %d]=%q router=%q last=%d cap=%d going=%v to=%d",
				delta, fbM.at, len(fbM.entries), fbM.entries[fbM.at].url, rM.Location(), hM.last, hM.cap, hM.going, hM.to)
		}
	}

	// Growth past a temporarily learned cap clears h.cap so later pushes aren't truncated.
	fbG, rG, hG := routerInBrowserMode(t, HistoryPath, "/app/", "/0", "/1", "/2")
	hG.cap = 2
	rG.Push("/3")
	fbG.settle(hG)
	if hG.cap != 0 || len(fbG.entries) != 4 {
		t.Fatalf("cap did not clear on growth: cap=%d entries=%v", hG.cap, fbG.entries)
	}
	rG.Go(-3)
	fbG.settle(hG)
	inStep(t, fbG, rG, hG)
}

// Whatever the app, its guard and the browser's user do, in whatever
// order, the browser ends up where the router is.
func TestRouterJSRandom(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  HistoryMode
		base  string
		max   int
		seeds uint64
	}{
		{"hash", HistoryHash, "", 0, 3000},
		{"path", HistoryPath, "/app", 0, 1500},
		{"capped", HistoryPath, "/app", 5, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for seed := range tc.seeds {
				rnd := rand.New(rand.NewPCG(seed, uint64(tc.mode)+uint64(tc.max)*8))
				fb, r, h := routerInBrowserMode(t, tc.mode, tc.base, "/0", "/1", "/2")
				fb.max = tc.max
				page := 2
				move := func() {
					switch page++; rnd.IntN(4) {
					case 0, 1:
						r.Push(fmt.Sprintf("/%d", page))
					case 2:
						r.Replace(fmt.Sprintf("/%d", page))
					default:
						r.Go(rnd.IntN(7) - 3)
					}
				}
				guard := func(NavigationEvent) bool {
					for range rnd.IntN(3) {
						move()
					}
					return rnd.IntN(2) == 0
				}
				r.BeforeNavigate = guard
				verify := func() {
					t.Helper()
					fb.settle(h)
					if tc.max == 0 {
						inStep(t, fb, r, h)
						return
					}
					n, ok := entryNumber(historyState())
					if !ok || n != r.base+r.at || h.going || len(fb.pendingGo) > 0 ||
						r.browserLocation(js.Global().Get("location")) != r.Location() {
						t.Fatalf("seed %d: browser at %d of %q, entry %d; router at %d of %d, from %d; going %v",
							seed, fb.at, fb.entries, n, r.at, len(r.entries), r.base, h.going)
					}
				}
				for range 12 {
					switch rnd.IntN(8) {
					case 0, 1, 2:
						move()
					case 3, 4:
						fb.goTo(h, rnd.IntN(7)-3)
					case 5:
						page++
						fb.typed(h, fmt.Sprintf("/typed%d", page))
					case 6:
						fb.settle(h)
					default:
						verify()
						if rnd.IntN(3) == 0 {
							r = fb.reload(h)
							r.BeforeNavigate = guard
						}
					}
				}
				verify()
			}
		})
	}
}

// After a reload at entry 2 the router has no record of entries 0 and 1.
func TestRouterBrowserBackPastReload(t *testing.T) {
	r := NewRouter("/detail")
	r.base = 2
	r.Transition = PageSlide
	tt := NewTester(func() {
		r.View(func(rt *Route) {
			if rt.Match("/detail") {
				rt.Transition(PageNone)
			}
			Text(rt.Path())
		})
	}, 400, 300)
	defer tt.Close()
	h := tabHistory{r: r}
	h.popped(js.ValueOf(map[string]any{stateKey: 0}), "/home")
	tt.Frame()
	if !tt.HasText("/home") || tt.Animating() {
		t.Errorf("back two entries: %q, animating %v", tt.Texts(), tt.Animating())
	}
}

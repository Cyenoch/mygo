//go:build js

package ui

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"syscall/js"
	"testing"
)

// A browser's history in memory, whose go waits for settle, as browsers go
// through theirs later.
type fakeBrowserEntry struct {
	state any
	hash  string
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

func installFakeBrowser(t *testing.T, initialHash string) *fakeBrowser {
	t.Helper()
	fb := &fakeBrowser{
		entries: []fakeBrowserEntry{{state: js.Null(), hash: initialHash}},
	}
	g := js.Global()
	prevHistory := g.Get("history")
	prevLocation := g.Get("location")

	loc := g.Get("Object").New()
	loc.Set("hash", initialHash)

	hist := g.Get("Object").New()
	hist.Set("state", js.Null())

	syncBrowser := func() {
		cur := fb.entries[fb.at]
		loc.Set("hash", cur.hash)
		hist.Set("state", cur.state)
		hist.Set("length", len(fb.entries))
	}
	syncBrowser()

	var pushFn, repFn, goFn js.Func
	pushFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		st, hash := args[0], args[2].String()
		fb.entries = append(fb.entries[:fb.at+1], fakeBrowserEntry{state: st, hash: hash})
		if n := len(fb.entries) - fb.max; fb.max > 0 && n > 0 {
			fb.entries = fb.entries[n:]
		}
		fb.at = len(fb.entries) - 1
		syncBrowser()
		return nil
	})
	repFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		st, hash := args[0], args[2].String()
		fb.entries[fb.at] = fakeBrowserEntry{state: st, hash: hash}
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

	t.Cleanup(func() {
		g.Set("history", prevHistory)
		g.Set("location", prevLocation)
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
	js.Global().Get("location").Set("hash", cur.hash)
	js.Global().Get("history").Set("state", cur.state)
	h.popped(historyState(), fragment())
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
	fb.entries = append(fb.entries[:fb.at+1], fakeBrowserEntry{state: js.Null(), hash: "#" + loc})
	js.Global().Get("history").Set("length", len(fb.entries))
	fb.goTo(h, 1)
}

// routerInBrowser returns a router that went to locs, following a browser.
func routerInBrowser(t *testing.T, locs ...string) (*fakeBrowser, *Router, *tabHistory) {
	t.Helper()
	fb := installFakeBrowser(t, "#"+locs[0])
	r := NewRouter(locs[0])
	h := &tabHistory{r: r, later: func(fn func()) { fb.later = fn }}
	prev := browserHistory
	browserHistory = h
	t.Cleanup(func() { browserHistory = prev })
	h.sync()
	for _, loc := range locs[1:] {
		r.Push(loc)
	}
	return fb, r, h
}

// reload has a new router follow the browser where it is.
func (fb *fakeBrowser) reload(h *tabHistory) *Router {
	r := NewRouter(fragment())
	n, _ := entryNumber(historyState())
	r.base = n
	*h = tabHistory{r: r, at: n, last: n, later: h.later}
	h.sync()
	return r
}

// inStep fails unless the browser shows the router's page and has its
// history.
func inStep(t *testing.T, fb *fakeBrowser, r *Router, h *tabHistory) {
	t.Helper()
	var hashes, locs []string
	for _, e := range fb.entries {
		hashes = append(hashes, e.hash)
	}
	for _, e := range r.entries {
		locs = append(locs, "#"+e.loc)
	}
	n, ok := entryNumber(historyState())
	first := fb.at - r.at
	if !ok || n != r.base+r.at || h.going || len(fb.pendingGo) > 0 || first < 0 || first+len(locs) > len(hashes) ||
		!slices.Equal(hashes[first:first+len(locs)], locs) {
		t.Fatalf("browser at %d of %q, entry %d; router at %d of %q, from %d; going %v", fb.at, hashes, n, r.at, locs, r.base, h.going)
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

// A browser keeping fewer entries than the router stays where it is.
func TestRouterJSShortHistory(t *testing.T) {
	fb, r, h := routerInBrowser(t, "/a")
	fb.max = 5
	for i := range 20 {
		r.Push(fmt.Sprintf("/p%d", i))
	}
	r.Go(-20)
	fb.settle(h)
	if r.Location() != "/a" || fragment() != "/a" || h.going {
		t.Fatalf("router at %s, browser at %s, going %v", r.Location(), fragment(), h.going)
	}
	r.Push("/x")
	fb.settle(h)
	if fragment() != "/x" {
		t.Fatalf("browser at %s", fragment())
	}
}

// Whatever the app, its guard and the browser's user do, in whatever
// order, the browser ends up where the router is.
func TestRouterJSRandom(t *testing.T) {
	for seed := range uint64(3000) {
		rnd := rand.New(rand.NewPCG(seed, 0))
		fb, r, h := routerInBrowser(t, "/0", "/1", "/2")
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
				fb.settle(h)
				inStep(t, fb, r, h)
				if rnd.IntN(3) == 0 {
					r = fb.reload(h)
					r.BeforeNavigate = guard
				}
			}
		}
		fb.settle(h)
		inStep(t, fb, r, h)
	}
}

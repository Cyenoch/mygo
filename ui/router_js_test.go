//go:build js

package ui

import (
	"fmt"
	"slices"
	"syscall/js"
	"testing"
)

type fakeBrowserEntry struct {
	state any
	hash  string
}

type fakeBrowser struct {
	entries    []fakeBrowserEntry
	at         int
	pushCalls  int
	repCalls   int
	goCalls    []int
	onPopstate js.Value
	pendingGo  []func()
}

func installFakeBrowser(t *testing.T, initialHash string) *fakeBrowser {
	t.Helper()
	fb := &fakeBrowser{
		entries: []fakeBrowserEntry{{state: js.Null(), hash: initialHash}},
	}
	g := js.Global()
	prevHistory := g.Get("history")
	prevLocation := g.Get("location")
	prevAdd := g.Get("addEventListener")

	loc := g.Get("Object").New()
	loc.Set("hash", initialHash)

	hist := g.Get("Object").New()
	hist.Set("state", js.Null())

	syncBrowser := func() {
		cur := fb.entries[fb.at]
		loc.Set("hash", cur.hash)
		hist.Set("state", cur.state)
	}

	var pushFn, repFn, goFn, addFn js.Func
	pushFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		fb.pushCalls++
		st, hash := args[0], args[2].String()
		fb.entries = append(fb.entries[:fb.at+1], fakeBrowserEntry{state: st, hash: hash})
		fb.at = len(fb.entries) - 1
		syncBrowser()
		return nil
	})
	repFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		fb.repCalls++
		st, hash := args[0], args[2].String()
		fb.entries[fb.at] = fakeBrowserEntry{state: st, hash: hash}
		syncBrowser()
		return nil
	})
	goFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		d := args[0].Int()
		fb.goCalls = append(fb.goCalls, d)
		next := fb.at + d
		if next < 0 || next >= len(fb.entries) || d == 0 {
			return nil
		}
		fb.pendingGo = append(fb.pendingGo, func() {
			fb.at = next
			syncBrowser()
			if !fb.onPopstate.IsUndefined() && !fb.onPopstate.IsNull() {
				fb.onPopstate.Invoke(js.Null())
			}
		})
		return nil
	})
	addFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		if args[0].String() == "popstate" {
			fb.onPopstate = args[1]
		}
		return nil
	})

	hist.Set("pushState", pushFn)
	hist.Set("replaceState", repFn)
	hist.Set("go", goFn)
	g.Set("history", hist)
	g.Set("location", loc)
	g.Set("addEventListener", addFn)

	t.Cleanup(func() {
		g.Set("history", prevHistory)
		g.Set("location", prevLocation)
		g.Set("addEventListener", prevAdd)
		pushFn.Release()
		repFn.Release()
		goFn.Release()
		addFn.Release()
	})
	return fb
}

func (fb *fakeBrowser) flush(h *tabHistory) {
	for len(fb.pendingGo) > 0 {
		fn := fb.pendingGo[0]
		fb.pendingGo = fb.pendingGo[1:]
		fn()
		h.popped(historyState(), fragment())
	}
}

func (fb *fakeBrowser) navigateBy(h *tabHistory, delta int) {
	fb.at += delta
	cur := fb.entries[fb.at]
	js.Global().Get("location").Set("hash", cur.hash)
	js.Global().Get("history").Set("state", cur.state)
	h.popped(historyState(), fragment())
	fb.flush(h)
}

func setupJSBrowser(t *testing.T, initial string) (*fakeBrowser, *Router, *tabHistory) {
	t.Helper()
	fb := installFakeBrowser(t, "#"+initial)
	r := NewRouter(initial)
	h := &tabHistory{r: r}
	prev := browserHistory
	browserHistory = h
	t.Cleanup(func() { browserHistory = prev })
	h.write("replaceState", r)
	return fb, r, h
}

func assertBrowserSynced(t *testing.T, fb *fakeBrowser, r *Router) {
	t.Helper()
	if h, ok := browserHistory.(*tabHistory); ok && h.waitingGo && len(fb.pendingGo) == 0 {
		t.Fatalf("wedged at %d %q waiting for %d %q (%d ops)", fb.at, fragment(), h.waitEntry, h.waitLoc, len(h.ops))
	}
	n, ok := stateEntry(historyState())
	if !ok || r.base+r.at != n || r.Location() != fragment() || fb.at != r.base+r.at {
		t.Fatalf("desync: router=%d(%q) browser=%d(%q) state=%d(%v) entries=%d",
			r.base+r.at, r.Location(), fb.at, fragment(), n, ok, len(fb.entries))
	}
	for i, en := range r.entries {
		j := r.base + i
		if j < 0 || j >= len(fb.entries) {
			t.Fatalf("slot %d missing for router %q (browser len=%d)", j, en.loc, len(fb.entries))
		}
		if fb.entries[j].hash != "#"+en.loc {
			t.Fatalf("slot %d mismatch: browser=%q router=%q", j, fb.entries[j].hash, en.loc)
		}
	}
}

func TestRouterJSBeforeNavigatePopstate(t *testing.T) {
	fb, r, h := setupJSBrowser(t, "/a")
	var events []NavigationEvent
	allow := true
	r.BeforeNavigate = func(ev NavigationEvent) bool {
		events = append(events, ev)
		return allow
	}

	r.Push("/b")
	r.Push("/c")

	// 1. Allowed manual hash edit stamps in place with replaceState and zero history.go calls.
	fb.goCalls = nil
	fb.entries = append(fb.entries[:fb.at+1], fakeBrowserEntry{state: js.Null(), hash: "#/typed"})
	fb.navigateBy(h, 1)
	if len(fb.goCalls) != 0 || r.Location() != "/typed" {
		t.Fatalf("allowed hash edit: goCalls=%v loc=%q", fb.goCalls, r.Location())
	}
	assertBrowserSynced(t, fb, r)

	// 2. Blocked 1-step browser Back restores browser via history.go(+1) without re-invoking guard.
	events = nil
	fb.goCalls = nil
	allow = false
	fb.navigateBy(h, -1)
	if !slices.Equal(fb.goCalls, []int{1}) || len(events) != 1 || events[0].Kind != NavigateBack {
		t.Fatalf("blocked back: goCalls=%v events=%+v", fb.goCalls, events)
	}
	assertBrowserSynced(t, fb, r)

	// 3. Blocked multi-step delta (-2) restores via history.go(+2) with a single guard call.
	events = nil
	fb.goCalls = nil
	fb.navigateBy(h, -2)
	if !slices.Equal(fb.goCalls, []int{2}) || len(events) != 1 {
		t.Fatalf("blocked -2: goCalls=%v events=%+v", fb.goCalls, events)
	}
	assertBrowserSynced(t, fb, r)

	// 4. Subsequent normal popstate works when guard allows it.
	events = nil
	fb.goCalls = nil
	allow = true
	fb.navigateBy(h, -1)
	if r.Location() != "/c" || len(fb.goCalls) != 0 || len(events) != 1 {
		t.Fatalf("allowed back: loc=%q goCalls=%v events=%+v", r.Location(), fb.goCalls, events)
	}
	assertBrowserSynced(t, fb, r)

	// 5. Post-reload k == -1 and k == len(entries) (including duplicate forward location).
	r.Replace("/b")
	fb.navigateBy(h, -1) // at /b (slot 1), slot 2 is also /b
	rDup := NewRouter("/b")
	rDup.base = 1
	var dupEvents []NavigationEvent
	dupAllow := false
	rDup.BeforeNavigate = func(ev NavigationEvent) bool {
		dupEvents = append(dupEvents, ev)
		return dupAllow
	}
	h.r = rDup
	fb.goCalls = nil
	fb.navigateBy(h, 1) // blocked forward to duplicate /b
	if !slices.Equal(fb.goCalls, []int{-1}) || len(dupEvents) != 1 || dupEvents[0].Kind != NavigateForward {
		t.Fatalf("blocked duplicate forward: goCalls=%v events=%+v", fb.goCalls, dupEvents)
	}
	dupAllow = true
	dupEvents = nil
	fb.goCalls = nil
	fb.navigateBy(h, 1) // allowed forward to distinct second /b entry
	if len(fb.goCalls) != 0 || len(dupEvents) != 1 || rDup.at != 1 || fb.at != 2 {
		t.Fatalf("allowed duplicate forward: goCalls=%v events=%+v at=%d fb.at=%d", fb.goCalls, dupEvents, rDup.at, fb.at)
	}
	assertBrowserSynced(t, fb, rDup)

	// Blocked k == -1.
	rPrev := NewRouter("/mid")
	rPrev.base = 1
	rPrev.BeforeNavigate = func(ev NavigationEvent) bool { return false }
	h.r = rPrev
	fb.entries = []fakeBrowserEntry{
		{state: map[string]any{stateKey: 0}, hash: "#/prev"},
		{state: map[string]any{stateKey: 1}, hash: "#/mid"},
	}
	fb.at = 1
	fb.goCalls = nil
	fb.navigateBy(h, -1)
	if !slices.Equal(fb.goCalls, []int{1}) || rPrev.Location() != "/mid" || rPrev.base != 1 {
		t.Fatalf("blocked k==-1: goCalls=%v loc=%q base=%d", fb.goCalls, rPrev.Location(), rPrev.base)
	}

	// 6. Post-reload Replace+true on k==-1 and k==len(entries) honors approved target.
	for _, dir := range []int{-1, 1} {
		fb2, _, h2 := setupJSBrowser(t, "/a")
		fb2.entries = []fakeBrowserEntry{
			{state: map[string]any{stateKey: 0}, hash: "#/a"},
			{state: map[string]any{stateKey: 1}, hash: "#/b"},
			{state: map[string]any{stateKey: 2}, hash: "#/c"},
			{state: map[string]any{stateKey: 3}, hash: "#/d"},
		}
		fb2.at = 2
		js.Global().Get("location").Set("hash", "#/c")
		js.Global().Get("history").Set("state", fb2.entries[2].state)
		rReload := NewRouter("/c")
		rReload.base = 2
		h2.r = rReload
		h2.cursor = 2
		rReload.BeforeNavigate = func(NavigationEvent) bool { rReload.Replace("/login"); return true }
		fb2.navigateBy(h2, dir)
		wantLoc := "/b"
		if dir > 0 {
			wantLoc = "/d"
		}
		if rReload.Location() != wantLoc {
			t.Fatalf("reload dir=%d Replace+true: loc=%q, want %q", dir, rReload.Location(), wantLoc)
		}
		assertBrowserSynced(t, fb2, rReload)
	}
}

func TestRouterJSBeforeNavigateRedirectsAndRaces(t *testing.T) {
	scenarios := []string{
		"go", "multiple", "fullpush", "fullmanual", "replaceTrue", "manualReplace",
		"manualFirstReplace", "interleave", "goThenReplace", "blockedHashMiddle",
		"blockedHashJump", "blockedHashTwoForwardThenGo", "manualBackThenJump",
		"repeat", "manualForward", "manualForwardReplace", "manualForwardPush",
		"manualTwoForwardPush", "reloadBackTwo", "reloadForwardTwo",
		"reloadPushBack", "reloadPushForward", "reloadPushAdjacent",
		"ordinaryPushBack", "manualPending", "manualPendingRejected",
		"manualWhileRestoring", "manualWhileReplacing", "manualForwardRestore",
		"manualBackRestore", "malformedPending", "fullPrev", "compact",
		"hashRedirect", "badHash", "lostWrite", "lostPush", "lostReplace",
		"lostUserPop", "plainPush", "unexpected", "alias", "serial", "replacePop",
	}
	for _, sc := range scenarios {
		t.Run(sc, func(t *testing.T) {
			fb, r, h := setupJSBrowser(t, "/a")
			r.Push("/b")
			r.Push("/c")
			r.Push("/d")

			manual := func(hash string) {
				fb.entries = append(fb.entries[:fb.at+1], fakeBrowserEntry{state: js.Null(), hash: hash})
				fb.navigateBy(h, 1)
			}
			jump := func(j int) {
				fb.at = j
				js.Global().Get("location").Set("hash", fb.entries[j].hash)
				js.Global().Get("history").Set("state", fb.entries[j].state)
				h.popped(historyState(), fragment())
			}

			switch sc {
			case "go":
				r.BeforeNavigate = func(NavigationEvent) bool { r.Go(-2); return false }
				fb.navigateBy(h, -1)
			case "multiple":
				r.BeforeNavigate = func(NavigationEvent) bool { r.Push("/x"); r.Push("/y"); return false }
				fb.navigateBy(h, -1)
			case "fullpush":
				for i := 4; i < maxHistory; i++ {
					r.Push(fmt.Sprintf("/p%d", i))
				}
				r.BeforeNavigate = func(NavigationEvent) bool { r.Push("/x"); return false }
				fb.navigateBy(h, -1)
			case "fullmanual":
				for i := 4; i < maxHistory; i++ {
					r.Push(fmt.Sprintf("/p%d", i))
				}
				manual("#/typed")
			case "replaceTrue":
				r.BeforeNavigate = func(NavigationEvent) bool { r.Replace("/x"); return true }
				fb.navigateBy(h, -1)
			case "manualReplace":
				r.BeforeNavigate = func(NavigationEvent) bool { r.Replace("/x"); return false }
				manual("#/typed")
				if fb.at+1 < len(fb.entries) {
					t.Fatalf("unexpected forward entry after manualReplace: %q", fb.entries[fb.at+1].hash)
				}
			case "manualFirstReplace":
				fb.navigateBy(h, -3)
				r.BeforeNavigate = func(NavigationEvent) bool { r.Replace("/login"); return false }
				manual("#/typed")
			case "interleave":
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.Kind != NavigateBack }
				fb.at--
				js.Global().Get("location").Set("hash", fb.entries[fb.at].hash)
				js.Global().Get("history").Set("state", fb.entries[fb.at].state)
				h.popped(historyState(), fragment())
				r.Push("/new")
				fb.flush(h)
			case "goThenReplace":
				r.BeforeNavigate = func(NavigationEvent) bool { r.Back(); r.Replace("/login"); return false }
				r.Push("/admin")
				fb.flush(h)
			case "blockedHashMiddle":
				fb.navigateBy(h, -2) // /b
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/typed" }
				manual("#/typed")
				r.Forward()
				fb.flush(h)
			case "blockedHashJump":
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/typed" }
				fb.entries = append(fb.entries, fakeBrowserEntry{state: js.Null(), hash: "#/typed"})
				fb.navigateBy(h, 1)  // reject #/typed at slot 4
				fb.navigateBy(h, -2) // back to /b (slot 1)
				fb.navigateBy(h, 3)  // jump +3 to #/typed (slot 4) -> must restore to /b (slot 1)
				if r.Location() != "/b" {
					t.Fatalf("after blocked jump: loc=%q, want /b", r.Location())
				}
			case "blockedHashTwoForwardThenGo":
				fb.navigateBy(h, -2) // at /b (slot 1), two forward entries /c, /d
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/typed" }
				manual("#/typed")
				r.Go(2)
				fb.flush(h)
				r.Push("/end")
				fb.flush(h)
			case "manualBackThenJump":
				r.BeforeNavigate = func(NavigationEvent) bool { r.Back(); return false }
				manual("#/typed")
				r.BeforeNavigate = nil
				fb.navigateBy(h, 2) // from /c (2) to tagged #/typed (4)
			case "repeat":
				fb.navigateBy(h, -2)
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/typed" }
				manual("#/typed")
				manual("#/typed")
				r.Forward()
				fb.flush(h)
				r.Forward()
				fb.flush(h)
			case "manualForward":
				fb.navigateBy(h, -2)
				r.BeforeNavigate = func(NavigationEvent) bool { r.Go(2); return false }
				manual("#/typed")
				r.Push("/next")
				fb.flush(h)
			case "manualForwardReplace", "manualForwardPush", "manualTwoForwardPush":
				fb.navigateBy(h, -2)
				r.BeforeNavigate = func(NavigationEvent) bool {
					if sc == "manualForwardPush" {
						r.Forward()
					} else {
						r.Go(2)
					}
					if sc == "manualForwardReplace" {
						r.Replace("/x")
					} else {
						r.Push("/x")
					}
					return false
				}
				manual("#/typed")
			case "reloadBackTwo", "reloadForwardTwo":
				delta := -2
				if sc == "reloadForwardTwo" {
					fb.navigateBy(h, -2)
					delta = 2
				}
				src := fb.at
				r = NewRouter(fragment())
				r.base = src
				h.r = r
				h.cursor = src
				r.BeforeNavigate = func(NavigationEvent) bool { r.Replace("/login"); return true }
				fb.navigateBy(h, delta)
				if fb.entries[src].hash != "#/login" {
					t.Fatalf("lost replace at source %d: got %q", src, fb.entries[src].hash)
				}
			case "reloadPushBack", "reloadPushForward", "reloadPushAdjacent", "ordinaryPushBack":
				delta := -2
				if sc == "reloadPushForward" {
					fb.navigateBy(h, -2)
					delta = 2
				} else if sc == "reloadPushAdjacent" {
					delta = -1
				}
				src := fb.at
				if sc != "ordinaryPushBack" {
					r = NewRouter(fragment())
					r.base = src
					h.r = r
					h.cursor = src
				}
				r.BeforeNavigate = func(NavigationEvent) bool { r.Push("/login"); return true }
				fb.navigateBy(h, delta)
				if src+1 >= len(fb.entries) || fb.entries[src+1].hash != "#/login" {
					t.Fatalf("push lost at %d: browser=%q router=%q entries=%d", src+1, fragment(), r.Location(), len(fb.entries))
				}
				if delta > 0 && r.Location() != "/login" {
					t.Fatalf("visited truncated forward entry %q", r.Location())
				}
			case "manualPending":
				r.Back()
				manual("#/typed")
			case "manualPendingRejected":
				r.Back()
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/typed" }
				manual("#/typed")
			case "manualWhileRestoring":
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/c" }
				jump(2)
				manual("#/typed")
			case "manualWhileReplacing":
				r.Back()
				r.Replace("/x")
				manual("#/typed")
			case "manualForwardRestore":
				fb.navigateBy(h, -2)
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/c" }
				jump(2)
				manual("#/typed")
			case "manualBackRestore":
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/b" }
				jump(1)
				manual("#/typed")
			case "malformedPending":
				r.Back()
				r.Replace("/newC")
				manual("#/bad%zz")
			case "fullPrev":
				for i := 4; i <= maxHistory; i++ {
					r.Push(fmt.Sprintf("/p%d", i))
				}
				r.BeforeNavigate = func(NavigationEvent) bool { r.Push("/x"); return true }
				fb.navigateBy(h, -maxHistory)
				if r.Location() != "/a" {
					t.Fatalf("fullPrev reached %q, want /a", r.Location())
				}
			case "compact":
				r.BeforeNavigate = func(NavigationEvent) bool {
					r.Push("/e")
					r.Replace("/f")
					r.Back()
					r.Replace("/g")
					r.Push("/h")
					r.Replace("/i")
					r.Back()
					return false
				}
				fb.navigateBy(h, -2)
			case "lostPush", "lostReplace":
				if sc == "lostPush" {
					r.Go(-2)
					r.Push("/x")
				} else {
					r.Back()
					r.Replace("/x")
				}
				jump(2)
				fb.flush(h)
				if fb.entries[2].hash != "#/x" {
					t.Fatalf("lost write at slot 2: got %q", fb.entries[2].hash)
				}
			case "lostUserPop":
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/c" }
				jump(2)
				jump(1)
				fb.flush(h)
				if r.Location() != "/b" {
					t.Fatalf("second user pop allowed /b, ended on %q", r.Location())
				}
			case "plainPush":
				r.Go(-2)
				r.Push("/x")
				fb.flush(h)
			case "hashRedirect":
				r.BeforeNavigate = func(NavigationEvent) bool { r.Back(); return false }
				manual("#/typed")
				r.BeforeNavigate = nil
				fb.navigateBy(h, 2)
			case "badHash":
				manual("#/bad%zz")
				fb.navigateBy(h, 1)
				r.Push("/next")
				fb.flush(h)
			case "lostWrite":
				r.Back()
				r.Replace("/newC")
				jump(1)
				fb.flush(h)
				if fb.entries[2].hash != "#/newC" {
					t.Fatalf("queued replace lost: slot 2=%q loc=%q", fb.entries[2].hash, r.Location())
				}
			case "unexpected":
				r.BeforeNavigate = func(ev NavigationEvent) bool {
					if ev.To == "/c" {
						r.Replace("/login")
						return false
					}
					return true
				}
				jump(2)
				jump(1)
				fb.flush(h)
			case "alias":
				manual("#/d/")
				if r.Location() != "/d" || fb.at != 3 {
					t.Fatalf("alias moved to fb.at=%d loc=%q", fb.at, r.Location())
				}
				fb.navigateBy(h, 1)
				r.Push("/e")
			case "serial":
				r.Go(-2)
				r.Replace("/b1")
				r.Forward()
				r.Push("/x")
				r.Back()
				r.Replace("/z")
				fb.flush(h)
			case "replacePop":
				r.BeforeNavigate = func(NavigationEvent) bool { r.Replace("/x"); r.Back(); r.Replace("/y"); return true }
				fb.navigateBy(h, -2)
			}
			assertBrowserSynced(t, fb, r)
		})
	}
}

func TestRouterJSClaimAndEncoding(t *testing.T) {
	for _, query := range []string{"hello world", "a ", "é😃", "test%20me", "x<y>`\"", "%f0%9f%98%83"} {
		t.Run("encoded/"+query, func(t *testing.T) {
			fb, r, h := setupJSBrowser(t, "/a")
			r.Push("/search?q=" + query)
			fb.entries[1].hash = js.Global().Get("URL").New(fb.entries[1].hash, "https://example.test/").Get("hash").String()
			r.Push("/other")
			r.Back()
			fb.flush(h)
			r.Push("/end")
			fb.flush(h)
			if fragment() != "/end" || h.waitingGo || len(h.ops) != 0 {
				t.Fatalf("browser=%q router=%q waiting=%v (%q) ops=%d", fragment(), r.Location(), h.waitingGo, h.waitLoc, len(h.ops))
			}
		})
	}

	for _, sc := range []string{"zero", "malformedInitial"} {
		t.Run(sc, func(t *testing.T) {
			fb, _, h := setupJSBrowser(t, "/a")
			h.r = nil
			var r Router
			if sc == "malformedInitial" {
				r = *NewRouter("/bad%zz")
			}
			js.Global().Get("location").Set("hash", "")
			js.Global().Get("history").Set("state", js.Null())
			h.claim(&r, &engine{host: &windowHost{}})
			if h.r != &r {
				t.Fatal("router did not claim history")
			}
			h.popstate.Release()
			fb.onPopstate = js.Undefined()
			fb.flush(h)
			assertBrowserSynced(t, fb, &r)
		})
	}

	for _, sc := range []string{"preMount", "claimPush"} {
		t.Run(sc, func(t *testing.T) {
			fb, r, h := setupJSBrowser(t, "/a")
			h.r = nil
			if sc == "preMount" {
				r.Push("/b")
				js.Global().Get("location").Set("hash", "")
			} else {
				js.Global().Get("location").Set("hash", "#/restricted")
				r.BeforeNavigate = func(NavigationEvent) bool { r.Push("/login"); return false }
			}
			js.Global().Get("history").Set("state", js.Null())
			h.claim(r, &engine{host: &windowHost{}})
			if h.r != r {
				t.Fatal("router did not claim history")
			}
			h.popstate.Release()
			fb.onPopstate = js.Undefined()
			r.BeforeNavigate = nil

			r.Back()
			fb.flush(h)
			r.Push("/after")
			fb.flush(h)
			if fragment() != "/after" || h.waitingGo || len(h.ops) != 0 {
				t.Fatalf("browser=%q router=%q waiting=%v (%q) ops=%d", fragment(), r.Location(), h.waitingGo, h.waitLoc, len(h.ops))
			}
			assertBrowserSynced(t, fb, r)
		})
	}
}

func TestRouterJSPendingMiddleManualEdits(t *testing.T) {
	scenarios := []string{
		"badBackMiddle", "badBackThenForward", "badBackThenJump", "badBackWithWrite",
		"rejectBackMiddle", "twoManual", "twoBadManual", "twoManualReject",
		"manualThenBad", "twoManualMixed", "manualDuringRejectForward",
		"manualDuringRejectBack", "manualDuringReplace",
	}
	for _, sc := range scenarios {
		t.Run(sc, func(t *testing.T) {
			fb, r, h := setupJSBrowser(t, "/a")
			for _, p := range []string{"/b", "/c", "/d", "/e"} {
				r.Push(p)
			}
			fb.navigateBy(h, -2)
			jump := func(j int) {
				fb.at = j
				js.Global().Get("location").Set("hash", fb.entries[j].hash)
				js.Global().Get("history").Set("state", fb.entries[j].state)
				h.popped(historyState(), fragment())
			}
			manual := func(hash string) {
				fb.entries = append(fb.entries[:fb.at+1], fakeBrowserEntry{state: js.Null(), hash: hash})
				jump(fb.at + 1)
			}
			reject := func(ev NavigationEvent) bool { return ev.To != "/typed" && ev.To != "/typed2" }

			switch sc {
			case "badBackMiddle", "badBackThenForward", "badBackThenJump", "badBackWithWrite":
				r.Back()
				if sc == "badBackWithWrite" {
					r.Replace("/newB")
				}
				manual("#/bad%zz")
				fb.flush(h)
				if sc == "badBackThenForward" {
					r.Go(2)
					fb.flush(h)
					r.Push("/end")
				} else if sc == "badBackThenJump" {
					r.Go(3)
					fb.flush(h)
					r.Push("/end")
				}
			case "rejectBackMiddle":
				r.Back()
				r.BeforeNavigate = reject
				manual("#/typed")
			case "twoManual":
				r.Back()
				manual("#/typed")
				manual("#/typed2")
			case "twoBadManual":
				r.Back()
				manual("#/bad%zz")
				manual("#/worse%zz")
			case "twoManualReject":
				r.Back()
				r.BeforeNavigate = reject
				manual("#/typed")
				manual("#/typed2")
			case "manualThenBad":
				r.Back()
				r.BeforeNavigate = reject
				manual("#/typed")
				manual("#/bad%zz")
			case "twoManualMixed":
				r.Back()
				r.BeforeNavigate = reject
				manual("#/typed")
				manual("#/permitted")
			case "manualDuringRejectForward":
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/d" }
				jump(3)
				manual("#/bad%zz")
			case "manualDuringRejectBack":
				r.BeforeNavigate = func(ev NavigationEvent) bool { return ev.To != "/b" }
				jump(1)
				manual("#/bad%zz")
			case "manualDuringReplace":
				r.Back()
				r.Replace("/x")
				r.BeforeNavigate = reject
				manual("#/typed")
			}
			fb.flush(h)
			assertBrowserSynced(t, fb, r)
		})
	}
}

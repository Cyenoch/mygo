package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/internal/platform"
)

func TestRouterBeforeNavigateNilAndInit(t *testing.T) {
	r := NewRouter("/start")
	if r.Location() != "/start" {
		t.Fatalf("NewRouter location = %q, want /start", r.Location())
	}
	r.Push("/next")
	if r.Location() != "/next" {
		t.Fatalf("Push with nil hook = %q, want /next", r.Location())
	}
	r.Back()
	if r.Location() != "/start" {
		t.Fatalf("Back with nil hook = %q, want /start", r.Location())
	}

	// Zero-value Router materializes "/" and guards public Replace/ReplaceForward.
	var zero Router
	var got NavigationEvent
	zero.BeforeNavigate = func(ev NavigationEvent) bool {
		got = ev
		return false
	}
	zero.Replace("/blocked")
	if zero.Location() != "/" || got != (NavigationEvent{From: "/", To: "/blocked", Kind: NavigateReplace}) {
		t.Fatalf("zero Replace: loc=%q ev=%+v", zero.Location(), got)
	}
	zero.ReplaceForward("/blocked2")
	if zero.Location() != "/" || got != (NavigationEvent{From: "/", To: "/blocked2", Kind: NavigateReplace}) {
		t.Fatalf("zero ReplaceForward: loc=%q ev=%+v", zero.Location(), got)
	}
}

func TestRouterBeforeNavigateAllSources(t *testing.T) {
	r := NewRouter("/home")
	r.Transition = PageNone

	var events []NavigationEvent
	allow := true
	r.BeforeNavigate = func(ev NavigationEvent) bool {
		events = append(events, ev)
		return allow
	}

	tt := NewTester(func() {
		Column().Children(func() {
			Row().Children(func() {
				BackButton(r)
				ForwardButton(r)
			})
			r.View(func(rt *Route) {
				switch {
				case rt.Match("/home"):
					rt.Title("Home")
					Link("Go notes", "notes")
				case rt.Match("/notes"):
					rt.Title("Notes")
					Link("Open 1", "/notes/1")
				case rt.Match("/notes/{id}"):
					rt.Title("Note " + rt.Param("id"))
					Text("Note " + rt.Param("id"))
				default:
					rt.Title("Page " + rt.Path())
					Text("Page " + rt.Path())
				}
			})
		})
	}, 400, 300)
	defer tt.Close()

	// Link resolves relative path before invoking BeforeNavigate.
	if err := tt.Click("Go notes"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Open 1"); err != nil {
		t.Fatal(err)
	}
	r.Replace("?tab=info")
	tt.Frame()
	r.ReplaceForward("/notes/2")
	tt.Frame()

	// BackButton and ForwardButton.
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Forward"); err != nil {
		t.Fatal(err)
	}

	// Keyboard shortcuts.
	tt.Key(backKey())
	tt.Key(forwardKey())
	tt.Key(0, KeyBack)
	tt.Key(0, KeyForward)

	// BackButton context menu multi-step Go.
	tt.RightClick("Back")
	if err := tt.ChooseMenuItem("Home"); err != nil {
		t.Fatal(err)
	}
	r.Go(2)
	tt.Frame()

	want := []NavigationEvent{
		{From: "/home", To: "/notes", Kind: NavigatePush},
		{From: "/notes", To: "/notes/1", Kind: NavigatePush},
		{From: "/notes/1", To: "/notes/1?tab=info", Kind: NavigateReplace},
		{From: "/notes/1?tab=info", To: "/notes/2", Kind: NavigateReplace},
		{From: "/notes/2", To: "/notes", Kind: NavigateBack},
		{From: "/notes", To: "/notes/2", Kind: NavigateForward},
		{From: "/notes/2", To: "/notes", Kind: NavigateBack},
		{From: "/notes", To: "/notes/2", Kind: NavigateForward},
		{From: "/notes/2", To: "/notes", Kind: NavigateBack},
		{From: "/notes", To: "/notes/2", Kind: NavigateForward},
		{From: "/notes/2", To: "/home", Kind: NavigateBack},
		{From: "/home", To: "/notes/2", Kind: NavigateForward},
	}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %+v, want %+v", events, want)
	}

	// Now block every navigation source and ensure state stays untouched.
	allow = false
	events = nil
	r.Push("/blocked")
	r.Replace("/blocked")
	r.ReplaceForward("/blocked")
	r.Back()
	r.Go(-2)
	tt.Click("Back")
	tt.Key(backKey())
	tt.Key(0, KeyBack)
	tt.RightClick("Back")
	if err := tt.ChooseMenuItem("Home"); err != nil {
		t.Fatal(err)
	}
	if r.Location() != "/notes/2" || !tt.HasText("Note 2") || !r.CanGoBack() || r.CanGoForward() {
		t.Fatalf("blocked navigation mutated router: loc=%q back=%v fwd=%v texts=%q",
			r.Location(), r.CanGoBack(), r.CanGoForward(), tt.Texts())
	}
	if len(events) != 9 {
		t.Fatalf("expected 9 blocked attempts, got %d: %+v", len(events), events)
	}

	// Blocking forward also works.
	allow = true
	r.Back()
	tt.Frame()
	allow = false
	r.Forward()
	tt.Click("Forward")
	tt.Key(forwardKey())
	tt.Key(0, KeyForward)
	if r.Location() != "/notes" {
		t.Fatalf("blocked forward moved to %q", r.Location())
	}

	if got := tt.Untracked(); len(got) != 0 {
		t.Errorf("untracked reads: %q", got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Errorf("owned writes: %q", got)
	}
	if got := tt.StaticEffects(); len(got) != 0 {
		t.Errorf("static effects: %q", got)
	}
	if n := tt.Timers(); n != 0 {
		t.Errorf("timers left running: %d", n)
	}
}

func TestRouterBeforeNavigateReentrant(t *testing.T) {
	// Case 1: redirect with Replace and return false.
	r := NewRouter("/home")
	var guardCalls int
	r.BeforeNavigate = func(ev NavigationEvent) bool {
		guardCalls++
		if ev.To == "/admin" {
			r.Replace("/login")
			return false
		}
		return true
	}
	r.Push("/admin")
	if guardCalls != 1 || r.Location() != "/login" || r.CanGoBack() {
		t.Fatalf("Replace+false: calls=%d loc=%q back=%v", guardCalls, r.Location(), r.CanGoBack())
	}

	// Case 2: redirect with Push and return false.
	r2 := NewRouter("/home")
	guardCalls = 0
	r2.BeforeNavigate = func(ev NavigationEvent) bool {
		guardCalls++
		if ev.To == "/admin" {
			r2.Push("/login")
			return false
		}
		return true
	}
	r2.Push("/admin")
	if guardCalls != 1 || r2.Location() != "/login" || !r2.CanGoBack() {
		t.Fatalf("Push+false: calls=%d loc=%q back=%v", guardCalls, r2.Location(), r2.CanGoBack())
	}
	r2.Back()
	if r2.Location() != "/home" {
		t.Fatalf("Push+false Back: loc=%q, want /home", r2.Location())
	}

	// Case 3: redirect with Replace and return true (must not recurse or corrupt stack).
	r3 := NewRouter("/home")
	guardCalls = 0
	r3.BeforeNavigate = func(ev NavigationEvent) bool {
		guardCalls++
		if ev.To == "/admin" {
			r3.Replace("/login")
			return true
		}
		return true
	}
	r3.Push("/admin")
	if guardCalls != 1 || r3.Location() != "/admin" {
		t.Fatalf("Replace+true: calls=%d loc=%q", guardCalls, r3.Location())
	}
	r3.Back()
	if r3.Location() != "/login" {
		t.Fatalf("Replace+true Back: loc=%q, want /login", r3.Location())
	}

	// Case 4: redirect with Push to same target and return true avoids duplicate entry.
	r4 := NewRouter("/home")
	r4.BeforeNavigate = func(ev NavigationEvent) bool {
		r4.Push(ev.To)
		return true
	}
	r4.Push("/admin")
	if len(r4.entries) != 2 || r4.Location() != "/admin" {
		t.Fatalf("Push(same)+true: len=%d loc=%q", len(r4.entries), r4.Location())
	}

	// Case 5: redirecting inside Back() with Replace and returning false or true.
	r5 := NewRouter("/home")
	r5.Push("/detail")
	r5.BeforeNavigate = func(ev NavigationEvent) bool {
		if ev.Kind == NavigateBack {
			r5.Replace("/login")
			return false
		}
		return true
	}
	r5.Back()
	if r5.Location() != "/login" || len(r5.entries) != 2 {
		t.Fatalf("Back+Replace+false: loc=%q len=%d", r5.Location(), len(r5.entries))
	}

	r6 := NewRouter("/home")
	r6.Push("/mid")
	r6.Push("/detail")
	r6.BeforeNavigate = func(ev NavigationEvent) bool {
		if ev.Kind == NavigateBack {
			r6.Replace("/login")
			return true
		}
		return true
	}
	r6.Back()
	if r6.Location() != "/mid" || r6.at != 1 {
		t.Fatalf("Back+Replace+true: loc=%q at=%d", r6.Location(), r6.at)
	}

	// Case 6: navigating a second router inside BeforeNavigate still triggers its own guard.
	other := NewRouter("/o1")
	var otherCalls int
	other.BeforeNavigate = func(NavigationEvent) bool {
		otherCalls++
		return true
	}
	r7 := NewRouter("/a")
	r7.BeforeNavigate = func(NavigationEvent) bool {
		other.Push("/o2")
		return true
	}
	r7.Push("/b")
	if otherCalls != 1 || other.Location() != "/o2" || r7.Location() != "/b" {
		t.Fatalf("nested other router: otherCalls=%d other=%q r7=%q", otherCalls, other.Location(), r7.Location())
	}

	// Case 7: Go() with guard redirecting and returning true follows approved target entry by identity.
	r8 := NewRouter("/a")
	r8.Push("/b")
	r8.Push("/c")
	r8.BeforeNavigate = func(ev NavigationEvent) bool {
		r8.Back()
		return true
	}
	r8.Back()
	if r8.Location() != "/b" || r8.at != 1 {
		t.Fatalf("Go+Back+true: loc=%q at=%d, want /b at 1", r8.Location(), r8.at)
	}

	// Case 8: Forward() with guard Push truncating target and returning true stops cleanly.
	r9 := NewRouter("/a")
	r9.Push("/b")
	r9.Back()
	r9.BeforeNavigate = func(ev NavigationEvent) bool {
		r9.Push("/other")
		return true
	}
	r9.Forward()
	if r9.Location() != "/other" || r9.at != 1 {
		t.Fatalf("Forward+Push(truncate)+true: loc=%q at=%d, want /other at 1", r9.Location(), r9.at)
	}

	// Case 9: Go() where guard replaces target or truncates history and returns
	// to the original index/pointer before returning true must not panic or
	// navigate to the replacement.
	for _, sc := range []string{"replace", "truncate"} {
		r10 := NewRouter("/a")
		r10.Push("/b")
		r10.Push("/c")
		r10.Go(-2)
		r10.BeforeNavigate = func(NavigationEvent) bool {
			if sc == "replace" {
				r10.Go(2)
				r10.Replace("/x")
				r10.Go(-2)
			} else {
				r10.Push("/x")
				r10.Back()
			}
			return true
		}
		r10.Go(2)
		if r10.Location() != "/a" || r10.at != 0 {
			t.Fatalf("Go(%s)+return-to-start+true: loc=%q at=%d, want /a at 0", sc, r10.Location(), r10.at)
		}
	}
}

func TestRouterBeforeNavigateSwipe(t *testing.T) {
	withOverscroll(t, overscrollBounce)

	// 1. BackGesture.Finish() blocked -> bounces back via peekGiveUp.
	r := NewRouter("/a")
	allow := true
	r.BeforeNavigate = func(NavigationEvent) bool { return allow }
	tt := NewTester(func() {
		r.View(func(rt *Route) {
			Text("page " + rt.Path())
			Box().Style(fillStyle)
		})
	}, 400, 400)
	defer tt.Close()

	r.Push("/a/b")
	tt.Advance(time.Second)
	allow = false
	g := r.BeginBack()
	g.Update(0.7)
	tt.Frame()
	if shownX(tt, "page /a/b") != 280 {
		t.Fatalf("mid-gesture x = %v, want 280", shownX(tt, "page /a/b"))
	}
	g.Finish()
	tt.Frame()
	if r.Path() != "/a/b" {
		t.Fatalf("blocked Finish moved to %q", r.Path())
	}
	tt.Advance(time.Second)
	if r.views[0].peek != nil || shownX(tt, "page /a/b") != 0 || tt.HasExactText("page /a") {
		t.Fatalf("after blocked Finish settle: peek=%v x=%v texts=%q", r.views[0].peek, shownX(tt, "page /a/b"), tt.Texts())
	}

	// 2. BackGesture.Finish() blocked with Replace redirect -> cleans peek and shows redirect target.
	r.BeforeNavigate = func(ev NavigationEvent) bool {
		if ev.Kind == NavigateBack {
			r.Replace("/login")
			return false
		}
		return true
	}
	g = r.BeginBack()
	g.Update(0.7)
	tt.Frame()
	g.Finish()
	tt.Advance(time.Second)
	if r.Path() != "/login" || r.views[0].peek != nil || !tt.HasExactText("page /login") {
		t.Fatalf("redirected Finish: path=%q peek=%v texts=%q", r.Path(), r.views[0].peek, tt.Texts())
	}

	// 3. Phone finger edge swipe blocked -> bounces back cleanly.
	r2 := NewRouter("/a")
	r2Allow := true
	r2.BeforeNavigate = func(NavigationEvent) bool { return r2Allow }
	tt2 := swipeTester(r2)
	defer tt2.Close()
	r2.Push("/a/b")
	tt2.Advance(time.Second)
	r2Allow = false
	swipeFrom(tt2, 300)
	tt2.Advance(200 * time.Millisecond)
	tt2.FingerUp(Point{300, 200})
	tt2.Advance(time.Second)
	if r2.Path() != "/a/b" || r2.views[0].peek != nil || shownX(tt2, "page /a/b") != 0 || tt2.HasExactText("page /a") {
		t.Fatalf("blocked edge swipe: path=%q peek=%v x=%v texts=%q",
			r2.Path(), r2.views[0].peek, shownX(tt2, "page /a/b"), tt2.Texts())
	}

	// 4. Android predictive back committed with KeyBack when blocked -> bounces back cleanly.
	tt2.send(platform.SurfaceEvent{Kind: platform.SurfaceBackGesture, Text: "started"})
	tt2.send(platform.SurfaceEvent{Kind: platform.SurfaceBackGesture, Text: "progress", Scale: 1})
	tt2.Key(0, KeyBack)
	tt2.Advance(time.Second)
	if r2.Path() != "/a/b" || r2.views[0].peek != nil || shownX(tt2, "page /a/b") != 0 || tt2.HasExactText("page /a") {
		t.Fatalf("blocked predictive back: path=%q peek=%v x=%v texts=%q",
			r2.Path(), r2.views[0].peek, shownX(tt2, "page /a/b"), tt2.Texts())
	}

	for _, check := range []*Tester{tt, tt2} {
		if got := check.Untracked(); len(got) != 0 {
			t.Errorf("untracked reads: %q", got)
		}
		if got := check.OwnedWrites(); len(got) != 0 {
			t.Errorf("owned writes: %q", got)
		}
		if got := check.StaticEffects(); len(got) != 0 {
			t.Errorf("static effects: %q", got)
		}
		if n := check.Timers(); n != 0 {
			t.Errorf("timers left running: %d", n)
		}
	}
}

func TestRouterBeforeNavigateQueryRedirectSwipe(t *testing.T) {
	withOverscroll(t, overscrollBounce)
	for _, kind := range []string{"begin", "android", "edge"} {
		t.Run(kind, func(t *testing.T) {
			rq := NewRouter("/a")
			ttq := swipeTester(rq)
			defer ttq.Close()
			rq.Push("/a/b")
			ttq.Advance(time.Second)
			rq.BeforeNavigate = func(NavigationEvent) bool {
				rq.Replace("?confirm=1")
				return false
			}
			switch kind {
			case "begin":
				g := rq.BeginBack()
				g.Update(0.7)
				ttq.Frame()
				g.Finish()
			case "android":
				ttq.send(platform.SurfaceEvent{Kind: platform.SurfaceBackGesture, Text: "started"})
				ttq.send(platform.SurfaceEvent{Kind: platform.SurfaceBackGesture, Text: "progress", Scale: 1})
				ttq.Key(0, KeyBack)
			case "edge":
				swipeFrom(ttq, 300)
				ttq.Advance(200 * time.Millisecond)
				ttq.FingerUp(Point{300, 200})
			}
			ttq.Advance(time.Second)
			ttq.Frame()
			if rq.Location() != "/a/b?confirm=1" || rq.views[0].peek != nil || shownX(ttq, "page /a/b") != 0 || ttq.FingersMoving() {
				t.Fatalf("query redirect %s: loc=%q peek=%v x=%v moving=%v",
					kind, rq.Location(), rq.views[0].peek != nil, shownX(ttq, "page /a/b"), ttq.FingersMoving())
			}
		})
	}
}

package ui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/style"
)

func TestRouterBackPreviewWithoutKeepAlive(t *testing.T) {
	r := NewRouter("/")
	r.MaxKeepAlive = -1
	var home Element
	tt := NewTester(func() {
		r.View(func(rt *Route) {
			if rt.Match("/") {
				home = rt.Page()
			}
			Text(rt.Path())
		})
	}, 400, 300)
	defer tt.Close()
	r.Push("/detail")
	tt.Advance(time.Second)
	if home.Valid() {
		t.Fatal("home stayed mounted with retention disabled")
	}
	g := r.BeginBack()
	g.Update(0.5)
	tt.Frame()
	if !home.Valid() || !tt.HasExactText("/") {
		t.Fatal("the gesture did not show home")
	}
	g.Cancel()
	tt.Advance(time.Second)
	if home.Valid() || tt.Timers() != 0 || r.Path() != "/detail" {
		t.Errorf("cancelled at %s, home mounted %v, %d timers", r.Path(), home.Valid(), tt.Timers())
	}
}

func TestRouterBackPreviewInsideLayout(t *testing.T) {
	for _, limit := range []int{0, -1} {
		r := NewRouter("/settings/edit")
		r.Transition = PageSlide
		r.MaxKeepAlive = limit
		var editor Element
		tt := NewTester(func() {
			r.View(func(rt *Route) {
				if rt.Match("/settings/{section...}") {
					rt.View(func(in *Route) {
						in.KeepAlive(false)
						editor = Text(in.Path())
						OnCleanup(Current().After(time.Hour, func() {}))
					})
				} else {
					Text(rt.Path())
				}
			})
		}, 400, 300)
		r.Push("/about")
		tt.Advance(slideTime)
		preview := func() *BackGesture {
			t.Helper()
			g := r.BeginBack()
			g.Update(0.6)
			tt.Frame()
			if !tt.HasExactText("/edit") || r.Path() != "/about" {
				t.Fatalf("limit %d: preview at %s shows %q", limit, r.Path(), tt.Texts())
			}
			return g
		}
		preview().Cancel()
		tt.Advance(slideTime)
		if editor.Valid() || tt.Timers() != 0 {
			t.Fatalf("limit %d: cancelled with editor mounted %v and %d timers", limit, editor.Valid(), tt.Timers())
		}
		g := preview()
		before := editor
		g.Finish()
		tt.Advance(slideTime)
		if !before.Valid() || r.Path() != "/settings/edit" || !tt.HasExactText("/edit") {
			t.Errorf("limit %d: lost the previewed editor at %s, showing %q", limit, r.Path(), tt.Texts())
		}
		tt.Close()
	}
}

func TestRouterBackPreviewAfterJump(t *testing.T) {
	for _, optOut := range []string{"/a", "/b"} {
		t.Run("drop"+optOut, func(t *testing.T) {
			r := NewRouter("/settings/a")
			r.Transition = PageSlide
			var b Element
			tt := NewTester(func() {
				r.View(func(rt *Route) {
					if !rt.Match("/settings/{section...}") {
						Text(rt.Path())
						return
					}
					rt.View(func(in *Route) {
						in.KeepAlive(in.Path() != optOut)
						if in.Match("/b") {
							b = in.Page()
							OnCleanup(Current().After(time.Hour, func() {}))
						}
						Text(in.Path())
					})
				})
			}, 400, 300)
			defer tt.Close()
			r.Push("/settings/b")
			tt.Advance(slideTime)
			original := b
			r.Push("/about")
			tt.Advance(slideTime)
			// The layout last showed /a, but Back goes to /b.
			r.Go(-2)
			tt.Advance(slideTime)
			r.Go(2)
			tt.Advance(slideTime)
			preview := func() *BackGesture {
				t.Helper()
				g := r.BeginBack()
				g.Update(0.6)
				tt.Frame()
				if !tt.HasExactText("/b") || tt.HasExactText("/a") || tt.Timers() != 1 {
					t.Fatalf("preview shows %q with %d timers", tt.Texts(), tt.Timers())
				}
				if optOut == "/a" && b != original {
					t.Fatal("the preview replaced the cached page")
				}
				return g
			}
			preview().Cancel()
			tt.Advance(slideTime)
			if b.Valid() != (optOut == "/a") || r.Path() != "/about" {
				t.Fatalf("cancelled at %s with /b mounted %v", r.Path(), b.Valid())
			}
			// Interrupt the slide back with a jump to the same layout's other page.
			timers := tt.Timers()
			preview().Cancel()
			tt.Frame()
			r.Go(-2)
			tt.Advance(slideTime)
			if len(tt.Texts()) != 1 || !tt.HasExactText("/a") || tt.Timers() != timers {
				t.Fatalf("interrupted at %s, showing %q with %d timers", r.Path(), tt.Texts(), tt.Timers())
			}
			r.Go(2)
			tt.Advance(slideTime)
			g := preview()
			before := b
			g.Finish()
			tt.Advance(slideTime)
			if !before.Valid() || !tt.HasExactText("/b") || tt.Timers() != 1 {
				t.Fatalf("finished on %q with %d timers", tt.Texts(), tt.Timers())
			}
			r.MaxKeepAlive = -1
			r.Forward()
			tt.Advance(slideTime)
			if before.Valid() || tt.Timers() != 0 {
				t.Errorf("after eviction: /b mounted %v, %d timers", before.Valid(), tt.Timers())
			}
		})
	}
}

// An app's own gesture takes a Router's page back on a desktop, with no
// fingers: the page before, a parameterized one kept as it was left,
// shows beneath; Cancel slides the page back and keeps the history, and
// Finish goes back one entry from where the gesture left the page.
func TestRouterBeginBack(t *testing.T) {
	r := NewRouter("/notes")
	states := map[string]*ScrollState{"1": NewScrollState(), "2": NewScrollState()}
	s := states["1"]
	tt := NewTester(func() {
		r.View(func(rt *Route) {
			switch {
			case rt.Match("/notes"):
				Text("All notes")
			case rt.Match("/notes/{id}"):
				Text("Note " + rt.Param("id"))
				ScrollView().TrackScroll(states[rt.Param("id")]).Style(style.Width(style.Fill), style.Height(100)).Children(func() {
					Box().Style(style.Height(1000), style.NoShrink(true))
				})
			}
		})
	}, 400, 300)
	if r.BeginBack() != nil {
		t.Fatal("no page before, yet a gesture")
	}
	var nilBack *BackGesture
	nilBack.Update(0.5) // does nothing
	nilBack.Finish()
	r.Push("/notes/1")
	tt.Advance(time.Second)
	s.ScrollTo(0, 300)
	tt.Frame()
	r.Push("/notes/2")
	tt.Advance(time.Second)
	g := r.BeginBack()
	if g == nil {
		t.Fatal("no gesture")
	}
	g.Update(0.25)
	tt.Frame()
	if !tt.HasExactText("Note 1") || shownX(tt, "Note 2") != 100 || shownX(tt, "Note 1") != -0.75*0.3*400 {
		t.Fatalf("following: %q, the page at %v, the one before at %v", tt.Texts(), shownX(tt, "Note 2"), shownX(tt, "Note 1"))
	}
	g.Cancel()
	g.Update(0.9) // ended: nothing
	tt.Advance(time.Second)
	if r.Path() != "/notes/2" || tt.HasExactText("Note 1") || shownX(tt, "Note 2") != 0 {
		t.Fatalf("cancelled: at %s, %q, the page at %v", r.Path(), tt.Texts(), shownX(tt, "Note 2"))
	}
	g = r.BeginBack()
	g.Update(0.7)
	tt.Frame()
	g.Finish()
	if r.Path() != "/notes/1" {
		t.Fatalf("finished: at %s", r.Path())
	}
	if x := shownX(tt, "Note 2"); x < 0.7*400*0.9 {
		t.Errorf("going back, the page starts from where the gesture left it: %v", x)
	}
	tt.Advance(time.Second)
	if tt.HasText("Note 2") || shownX(tt, "Note 1") != 0 || s.Y() != 300 {
		t.Errorf("gone back: %q, at %v, scrolled to %v", tt.Texts(), shownX(tt, "Note 1"), s.Y())
	}
	g.Finish() // ended: nothing
	if r.Path() != "/notes/1" {
		t.Errorf("a gesture ended went back again: at %s", r.Path())
	}
	// Right to left, the page goes to the left.
	tt.SetDirection(RightToLeft)
	tt.Frame()
	g = r.BeginBack()
	g.Update(0.25)
	tt.Frame()
	if x := shownX(tt, "Note 1"); x != -100 {
		t.Errorf("right to left: the page at %v", x)
	}
	g.Cancel()
	tt.Advance(time.Second)
	// With less motion, the pages do not slide: Finish goes back all the
	// same.
	tt.SetReduceMotion(true)
	r.Push("/notes/2")
	tt.Advance(time.Second)
	g = r.BeginBack()
	g.Update(0.5)
	tt.Frame()
	if g == nil || tt.HasExactText("Note 1") || shownX(tt, "Note 2") != 0 {
		t.Fatalf("less motion: the page moved, %q", tt.Texts())
	}
	g.Finish()
	tt.Frame()
	if r.Path() != "/notes/1" {
		t.Errorf("less motion, finished: at %s", r.Path())
	}
}

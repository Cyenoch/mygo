//go:build js

package ui

import (
	"strings"
	"syscall/js"
	"time"

	"github.com/egoist/mygo/internal/reactive"
)

func init() { browserHistory = &tabHistory{} }

// tabHistory is the history of the browser's tab: the router following
// it keeps its location in the URL's fragment, as "#/notes/42", and the
// number of its entry (Router.base + Router.at) in the state of the
// browser's entry, which tells where the browser's back and forward
// buttons go among the router's entries. The router moves first and the
// browser follows (sync), or the browser moves and the router follows or,
// as BeforeNavigate says, stays, which takes the browser back (popped).
type tabHistory struct {
	r *Router
	e *engine
	// at is the number of the browser's entry, and last the highest it is
	// known to have.
	at, last int
	// going tells that the browser was asked to go to entry to, which its
	// popstate says it did: what the router does meanwhile waits for it.
	going bool
	to    int
	// pops counts the popstates, and later runs a function once none came
	// for a moment.
	pops  int
	later func(fn func())
	// popping tells that the router follows the browser (popped).
	popping  bool
	popstate js.Func
}

// stateKey is the property of history.state holding an entry's number.
const stateKey = "mygoEntry"

// claim has r, shown in e, follow the history when no open window's
// router does: it shows the page of the URL's fragment, if any, and takes
// over the browser's entry.
func (h *tabHistory) claim(r *Router, e *engine) {
	if h.r == r {
		return
	}
	// A Tester's routers leave the page's history alone, as do those of
	// an app in a frame of another page, whose history the tab's is too.
	if _, ok := e.host.(*windowHost); !ok || !js.Global().Get("top").Equal(js.Global().Get("self")) {
		return
	}
	if h.r != nil && h.e != nil && !h.e.closed {
		return
	}
	h.r, h.e = r, e
	h.later = func(fn func()) {
		pops := h.pops
		time.AfterFunc(100*time.Millisecond, func() {
			e.host.post(func() {
				if h.r == r && h.pops == pops && !e.closed {
					e.handle(fn)
				}
			})
		})
	}
	if h.popstate.IsUndefined() {
		h.popstate = js.FuncOf(func(js.Value, []js.Value) any {
			r, e := h.r, h.e
			if r == nil || e == nil || e.closed {
				return nil
			}
			state, loc := historyState(), fragment()
			e.host.post(func() {
				if h.r == r {
					e.handle(func() { h.popped(state, loc) })
				}
			})
			return nil
		})
		js.Global().Call("addEventListener", "popstate", h.popstate)
	}
	r.current()
	if loc := fragment(); loc != "" {
		h.popping = true
		// BeforeNavigate may write the app's signals, as in a handler.
		reactive.Handle(func() { r.Replace(loc) })
		h.popping = false
	}
	// After a reload, the browser's entry has its number: the entries
	// before and after it come back as the router's (popped).
	n, _ := entryNumber(historyState())
	h.at, h.last, h.going = n, n, false
	r.base = max(0, n-r.at)
	h.sync()
}

func (h *tabHistory) moved(r *Router) {
	if h.r == r {
		h.sync()
	}
}

// sync has the browser's history follow the router's: it writes the
// entries the browser lacks, in the place of another (replaceState) or
// after the one before, which drops those that follow (pushState), and
// goes to the one shown. Where it has to go through the history, it goes
// on from there once the browser did.
func (h *tabHistory) sync() {
	if h.going || h.popping {
		return
	}
	r := h.r
	// A location typed in drops the browser's entries after it, the
	// router's among them: they follow its last.
	r.base = min(r.base, h.last+1)
	for i, e := range r.entries {
		if e.inTab {
			continue
		}
		n, final := r.base+i, i == len(r.entries)-1
		// The browser's entries after the router's last go as it is pushed.
		if h.last >= n && (i == 0 || h.at != n-1 && (!final || h.last == n)) {
			if !h.goTo(n) {
				return
			}
			h.write("replaceState", n, e.loc)
		} else {
			if !h.goTo(n - 1) {
				return
			}
			h.write("pushState", n, e.loc)
			h.drop(n + 1)
		}
		e.inTab = true
	}
	h.goTo(r.base + r.at)
}

// goTo takes the browser to entry n and reports whether it is there
// already: else popped goes on, once it is.
func (h *tabHistory) goTo(n int) bool {
	if n == h.at {
		return true
	}
	history := js.Global().Get("history")
	if h.at-n >= history.Get("length").Int() {
		// Browsers keep fewer entries than a router (50, in Chrome), and
		// go nowhere past their first: this one takes the place of n.
		h.write("replaceState", n, h.r.entries[n-h.r.base].loc)
		return true
	}
	h.going, h.to = true, n
	history.Call("go", n-h.at)
	return false
}

// write records entry n, of location loc, in the browser's current one
// (replaceState) or a new one (pushState).
func (h *tabHistory) write(method string, n int, loc string) {
	js.Global().Get("history").Call(method, map[string]any{stateKey: n}, "", "#"+loc)
	h.at, h.last = n, max(h.last, n)
}

// drop notes that the browser forgot its entries from the n-th on.
func (h *tabHistory) drop(n int) {
	h.last = n - 1
	for _, e := range h.r.entries[min(max(0, n-h.r.base), len(h.r.entries)):] {
		e.inTab = false
	}
}

// popped has the router follow the browser, which went to another of its
// entries, with its own buttons or as sync asked, or to a location typed
// into the address bar, which has no number. Where the router does not
// follow, sync takes the browser back. A user going elsewhere just as the
// browser goes where sync asked is taken back too, once it stands still:
// asked again at once, it could go both ways in turn.
func (h *tabHistory) popped(state js.Value, loc string) {
	if loc == "" {
		loc = "/"
	}
	h.pops++
	n, numbered := entryNumber(state)
	if numbered && h.going && n != h.to {
		h.at, h.last = n, max(h.last, n)
		h.later(func() { h.going = false; h.sync() })
		return
	}
	asked := h.going
	h.going = false
	if numbered {
		h.at, h.last = n, max(h.last, n)
	} else {
		n = h.at + 1
		h.drop(n)
		h.write("replaceState", n, loc)
	}
	if !numbered || !asked {
		h.popping = true
		h.follow(n, loc, numbered)
		h.popping = false
	}
	h.sync()
}

// follow shows the router's entry n: one it has; next to its first or
// last, as after a reload, where it had none before, a new one there; and
// a location typed, as a page pushed.
func (h *tabHistory) follow(n int, loc string, numbered bool) {
	r := h.r
	k := n - r.base
	if !numbered {
		r.Push(loc)
		return
	}
	if k >= 0 && k < len(r.entries) {
		r.Go(k - r.at)
		return
	}
	kind := NavigateForward
	if k < 0 {
		kind = NavigateBack
	}
	loc, p, ok := r.resolve(loc)
	if !ok || !r.allow(loc, kind) {
		return
	}
	e := &routeEntry{loc: loc, inTab: true}
	switch k {
	case -1:
		e.pages = r.shared(r.entries[0], p)
		r.entries = append([]*routeEntry{e}, r.entries...)
		r.base--
		r.at, r.step = 0, -1
		r.changed()
	case len(r.entries):
		r.at = k - 1
		e.pages = r.shared(r.entries[r.at], p)
		r.add(e)
	default:
		// Out of what the router knows: the entry starts its history anew.
		r.entries, r.at, r.base = []*routeEntry{e}, 0, n
		r.step = 0
		r.changed()
	}
}

// entryNumber returns the number of the entry with state, if it has one.
func entryNumber(state js.Value) (int, bool) {
	if state.Type() != js.TypeObject || state.Get(stateKey).Type() != js.TypeNumber {
		return 0, false
	}
	return state.Get(stateKey).Int(), true
}

// historyState returns history.state.
func historyState() js.Value { return js.Global().Get("history").Get("state") }

// fragment returns the location in the URL's fragment, "" without one:
// "#/notes/42" is "/notes/42".
func fragment() string {
	hash := js.Global().Get("location").Get("hash").String()
	loc, ok := strings.CutPrefix(hash, "#")
	if !ok || !strings.HasPrefix(loc, "/") {
		return ""
	}
	return loc
}

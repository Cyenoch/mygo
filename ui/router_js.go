//go:build js

package ui

import (
	"slices"
	"strings"
	"syscall/js"
)

func init() { browserHistory = &tabHistory{} }

type browserOpKind uint8

const (
	opPush browserOpKind = iota
	opReplace
	opGo
)

type browserOp struct {
	kind  browserOpKind
	entry int
	loc   string
}

// tabHistory is the history of the browser's tab: the router following
// it keeps its location in the URL's fragment, as "#/notes/42", and the
// number of its entry (Router.base + Router.at) in the state of the
// browser's entry, which tells where the browser's back and forward
// buttons go among the router's entries.
type tabHistory struct {
	r *Router
	e *engine
	// cursor is the browser's current physical mygoEntry index.
	cursor int
	// popping records router operations performed during popped() so they
	// can be reconciled against the browser's shifted cursor.
	popping   bool
	popOps    []browserOp
	ops       []browserOp
	waitingGo bool
	waitStale bool
	waitEntry int
	waitLoc   string
	popstate  js.Func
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
	if loc := fragment(); loc != "" {
		h.popping = true
		h.popOps = nil
		r.Replace(loc)
		h.popOps = nil
		h.popping = false
	}
	// Restore base from browser state on reload, then ensure every entry in r has
	// a backing physical browser slot before any traversal runs.
	r.current()
	n, _ := stateEntry(historyState())
	r.base = n
	h.ops = nil
	h.waitingGo = false
	h.waitStale = false
	h.waitLoc = ""
	h.cursor = r.base
	callHistory("replaceState", r.base, r.entries[0].loc)
	for i := 1; i < len(r.entries); i++ {
		h.cursor = r.base + i
		callHistory("pushState", h.cursor, r.entries[i].loc)
	}
	if r.at != len(r.entries)-1 {
		h.enqueue(browserOp{kind: opGo, entry: r.base + r.at, loc: r.current().loc})
	}
}

func (h *tabHistory) pushed(r *Router) { h.record(r, opPush, r.base+r.at, r.current().loc) }

func (h *tabHistory) replaced(r *Router) { h.record(r, opReplace, r.base+r.at, r.current().loc) }

// went follows the router's Back and Forward: the browser goes as far,
// and its popstate finds the router there already.
func (h *tabHistory) went(r *Router, n int) {
	dest := r.at + n
	h.record(r, opGo, r.base+dest, r.entries[dest].loc)
}

func (h *tabHistory) record(r *Router, kind browserOpKind, entry int, loc string) {
	if h.r != r {
		return
	}
	op := browserOp{kind: kind, entry: entry, loc: loc}
	if h.popping {
		h.popOps = append(h.popOps, op)
		return
	}
	h.enqueue(op)
}

// write records the router's entry in the browser's current one
// (replaceState) or a new one (pushState).
func (h *tabHistory) write(method string, r *Router) {
	entry := r.base + r.at
	h.cursor = entry
	callHistory(method, entry, r.current().loc)
}

func callHistory(method string, entry int, loc string) {
	state := map[string]any{stateKey: entry}
	js.Global().Get("history").Call(method, state, "", "#"+escapeFragment(loc))
}

func (h *tabHistory) enqueue(ops ...browserOp) {
	h.ops = append(h.ops, ops...)
	h.drain()
}

func (h *tabHistory) drain() {
	for len(h.ops) > 0 && !h.waitingGo {
		op := h.ops[0]
		h.ops = h.ops[1:]
		switch op.kind {
		case opPush:
			if h.cursor != op.entry-1 {
				h.ops = append([]browserOp{op}, h.ops...)
				h.goTo(op.entry-1, "")
				return
			}
			h.cursor = op.entry
			callHistory("pushState", op.entry, op.loc)
		case opReplace:
			if h.cursor != op.entry {
				h.ops = append([]browserOp{op}, h.ops...)
				h.goTo(op.entry, "")
				return
			}
			h.cursor = op.entry
			callHistory("replaceState", op.entry, op.loc)
		case opGo:
			if op.entry == h.cursor {
				continue
			}
			h.goTo(op.entry, op.loc)
			return
		}
	}
}

func (h *tabHistory) goTo(entry int, loc string) {
	delta := entry - h.cursor
	if delta == 0 {
		return
	}
	h.waitingGo = true
	h.waitStale = false
	h.waitEntry = entry
	h.waitLoc = loc
	js.Global().Get("history").Call("go", delta)
}

// popped shows the router's entry the browser went to: by its number,
// where the router has it; next to the router's first or last entry, as
// after a reload, where the router had none before, a new one there; and
// a location typed into the address bar, as a page pushed.
func (h *tabHistory) popped(state js.Value, loc string) {
	r := h.r
	if loc == "" {
		loc = "/"
	}
	entryNum, hasEntry := stateEntry(state)
	var carried []browserOp
	if h.waitingGo {
		if hasEntry && entryNum == h.waitEntry && (h.waitLoc == "" || sameFragment(loc, h.waitLoc)) {
			stale := h.waitStale
			h.waitingGo = false
			h.waitStale = false
			h.waitLoc = ""
			h.cursor = entryNum
			h.drain()
			if stale && !h.waitingGo && h.cursor != r.base+r.at {
				h.enqueue(browserOp{kind: opGo, entry: r.base + r.at, loc: r.current().loc})
			}
			return
		}
		if !hasEntry && h.waitEntry >= h.cursor+1 {
			// Manual edit overwrote forward slots including the pending target.
			h.waitingGo = false
			h.waitStale = false
			h.waitLoc = ""
		} else {
			// Unexpected popstate arrived before the in-flight traversal settled: keep
			// tracking that pending callback via waitStale, and carry queued writes.
			h.waitStale = true
		}
		for _, op := range h.ops {
			if isWriteOp(op) {
				carried = append(carried, op)
			}
		}
		h.ops = nil
	}
	curBefore := r.current()
	atBefore, baseBefore := r.at, r.base
	staleSlot := hasEntry && hasPendingWriteAt(carried, entryNum)
	guardStart := len(carried)
	browserPos := entryNum
	if !hasEntry {
		browserPos = h.cursor + 1
	}
	h.cursor = browserPos

	h.popping = true
	h.popOps = carried
	defer func() {
		h.popping = false
		h.popOps = nil
	}()

	if !hasEntry {
		fallbackLoc := curBefore.loc
		resolved, _, ok := r.resolve(loc)
		if ok {
			loc = resolved
			r.push(loc, NavigatePush)
			if len(h.popOps) == 1 && h.popOps[0].kind == opPush && r.base+r.at == browserPos && sameFragment(r.current().loc, loc) && !h.waitingGo {
				h.enqueue(browserOp{kind: opReplace, entry: r.base + r.at, loc: r.current().loc})
				return
			}
			fallbackLoc = loc
		}
		if h.waitingGo {
			stampLoc := fallbackLoc
			if browserPos >= r.base && browserPos < r.base+len(r.entries) {
				stampLoc = r.entries[browserPos-r.base].loc
			}
			callHistory("replaceState", browserPos, stampLoc)
			if len(h.popOps) == 0 && browserPos > r.base+len(r.entries)-1 {
				h.enqueue(browserOp{kind: opGo, entry: r.base + r.at, loc: r.current().loc})
				return
			}
		}
		if len(h.popOps) == 0 && r.base == baseBefore && r.at == atBefore && r.current() == curBefore {
			h.restoreManual(r, browserPos, fallbackLoc)
			return
		}
		h.reconcile(r, browserPos, fallbackLoc, true)
		return
	}

	resolved, _, ok := r.resolve(loc)
	if !ok {
		if browserPos == baseBefore+atBefore {
			h.enqueue(browserOp{kind: opReplace, entry: browserPos, loc: curBefore.loc})
		} else {
			h.enqueue(browserOp{kind: opGo, entry: baseBefore + atBefore, loc: curBefore.loc})
		}
		return
	}
	loc = resolved

	k := entryNum - r.base
	switch {
	case k >= 0 && k < len(r.entries) && sameFragment(r.entries[k].loc, loc):
		r.Go(k - r.at)
	case staleSlot:
		// An unflushed write targets entryNum, so the browser's old entry is stale.
	case k == -1:
		if r.allow(curBefore.loc, loc, NavigateBack) {
			switch idx := entryNum - r.base; {
			case idx == -1:
				e := &routeEntry{loc: loc}
				e.pages = r.shared(r.entries[0], escapedPathOf(loc))
				r.entries = append([]*routeEntry{e}, r.entries...)
				r.base--
				r.at, r.step = 0, -1
				r.changed()
			case idx >= 0 && idx < len(r.entries) && sameFragment(r.entries[idx].loc, loc):
				if idx != r.at {
					r.step = idx - r.at
					r.at = idx
					r.changed()
				}
			default:
				r.entries, r.at, r.base = []*routeEntry{{loc: loc}}, 0, entryNum
				r.step = 0
				r.changed()
			}
		}
	case k == len(r.entries):
		if r.allow(curBefore.loc, loc, NavigateForward) && !hasPushAtOrBefore(h.popOps[guardStart:], entryNum) {
			switch idx := entryNum - r.base; {
			case idx == len(r.entries):
				last := r.entries[len(r.entries)-1]
				e := &routeEntry{loc: loc, pages: r.shared(last, escapedPathOf(loc))}
				r.entries = append(r.entries, e)
				if n := len(r.entries) - maxHistory; n > 0 {
					r.entries = r.entries[n:]
					r.base += n
				}
				r.at = len(r.entries) - 1
				r.step = 1
				r.changed()
			case idx >= 0 && idx < len(r.entries) && sameFragment(r.entries[idx].loc, loc) && idx != r.at:
				r.step = idx - r.at
				r.at = idx
				r.changed()
			}
		}
	default:
		kind := NavigateForward
		if k < r.at {
			kind = NavigateBack
		} else if k == r.at {
			kind = NavigateReplace
		}
		if r.allow(curBefore.loc, loc, kind) && !hasPushAtOrBefore(h.popOps[guardStart:], entryNum) {
			if idx := entryNum - r.base; idx < 0 || idx >= len(r.entries) || !sameFragment(r.entries[idx].loc, loc) {
				// Out of what the router knows: the entry starts its history anew.
				r.entries, r.at, r.base = []*routeEntry{{loc: loc}}, 0, entryNum
				r.step = 0
				r.changed()
			} else if idx != r.at {
				r.step = idx - r.at
				r.at = idx
				r.changed()
			}
		}
	}

	if !slices.ContainsFunc(h.popOps, isWriteOp) && r.base+r.at == browserPos && sameFragment(r.current().loc, loc) {
		return
	}
	if len(h.popOps) == 0 && r.base == baseBefore && r.at == atBefore && r.current() == curBefore {
		if browserPos == baseBefore+atBefore {
			h.enqueue(browserOp{kind: opReplace, entry: browserPos, loc: r.current().loc})
			return
		}
		h.enqueue(browserOp{kind: opGo, entry: baseBefore + atBefore, loc: curBefore.loc})
		return
	}
	h.reconcile(r, browserPos, loc, false)
}

func isWriteOp(op browserOp) bool { return op.kind == opPush || op.kind == opReplace }

func hasPendingWriteAt(ops []browserOp, entry int) bool {
	for _, op := range ops {
		if (op.kind == opReplace && op.entry == entry) || (op.kind == opPush && op.entry <= entry) {
			return true
		}
	}
	return false
}

func hasPushAtOrBefore(ops []browserOp, entry int) bool {
	for _, op := range ops {
		if op.kind == opPush && op.entry <= entry {
			return true
		}
	}
	return false
}

func sameFragment(a, b string) bool {
	return a == b || escapeFragment(a) == escapeFragment(b)
}

func escapeFragment(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7f || c == '"' || c == '<' || c == '>' || c == '`' {
			if b.Len() == 0 {
				b.Grow(len(s) + 8)
				b.WriteString(s[:i])
			}
			const hex = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0f])
		} else if b.Len() > 0 {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return s
	}
	return b.String()
}

// compactWrites collapses h.popOps into an ordered write plan that preserves
// push truncation and latest replacements, even outside r's retained window.
func compactWrites(ops []browserOp) []browserOp {
	var plan []browserOp
	for _, op := range ops {
		switch op.kind {
		case opPush:
			plan = slices.DeleteFunc(plan, func(w browserOp) bool { return w.entry >= op.entry })
			plan = append(plan, op)
		case opReplace:
			if i := slices.IndexFunc(plan, func(w browserOp) bool { return w.entry == op.entry }); i >= 0 {
				plan[i].loc = op.loc
			} else {
				plan = append(plan, op)
			}
		}
	}
	return plan
}

// restoreManual repairs browser history after a manual hash navigation at
// browserPos was blocked or superseded: any truncated retained suffix is
// reconstructed, or an out-of-range slot is tagged with loc before returning to r.
func (h *tabHistory) restoreManual(r *Router, browserPos int, loc string) {
	firstSlot, lastSlot := r.base, r.base+len(r.entries)-1
	if browserPos >= firstSlot && browserPos <= lastSlot {
		h.enqueue(browserOp{kind: opReplace, entry: browserPos, loc: r.entries[browserPos-r.base].loc})
		for s := browserPos + 1; s <= lastSlot; s++ {
			h.enqueue(browserOp{kind: opPush, entry: s, loc: r.entries[s-r.base].loc})
		}
	} else {
		h.enqueue(browserOp{kind: opReplace, entry: browserPos, loc: loc})
	}
	h.enqueue(browserOp{kind: opGo, entry: r.base + r.at, loc: r.current().loc})
}

// reconcile aligns browser history slots and cursor with r after
// BeforeNavigate redirected or pending writes overlapped popped().
func (h *tabHistory) reconcile(r *Router, browserPos int, loc string, manual bool) {
	plan := compactWrites(h.popOps)
	if len(plan) == 0 {
		// Pure traversal (e.g. Go/Back/Forward inside BeforeNavigate).
		if manual {
			h.restoreManual(r, browserPos, loc)
			return
		}
		h.enqueue(browserOp{kind: opGo, entry: r.base + r.at, loc: r.current().loc})
		return
	}

	if manual {
		firstSlot, lastSlot := r.base, r.base+len(r.entries)-1
		start := browserPos
		for _, w := range plan {
			if w.entry < start {
				start = w.entry
			}
		}
		if start <= lastSlot {
			start = max(start, firstSlot)
			if start == browserPos {
				h.enqueue(browserOp{kind: opReplace, entry: browserPos, loc: r.entries[browserPos-r.base].loc})
				start++
			} else if start > firstSlot {
				h.enqueue(browserOp{kind: opGo, entry: start - 1})
			} else {
				h.enqueue(
					browserOp{kind: opGo, entry: firstSlot},
					browserOp{kind: opReplace, entry: firstSlot, loc: r.entries[0].loc},
				)
				start = firstSlot + 1
			}
			for s := start; s <= lastSlot; s++ {
				h.enqueue(browserOp{kind: opPush, entry: s, loc: r.entries[s-r.base].loc})
			}
			if r.base+r.at != lastSlot {
				h.enqueue(browserOp{kind: opGo, entry: r.base + r.at, loc: r.current().loc})
			}
			return
		}
		h.enqueue(browserOp{kind: opReplace, entry: browserPos, loc: loc})
		h.enqueue(plan...)
		h.enqueue(browserOp{kind: opGo, entry: r.base + r.at, loc: r.current().loc})
		return
	}

	h.enqueue(plan...)
	if !h.waitingGo && len(h.ops) == 0 && h.cursor == r.base+r.at {
		return
	}
	h.enqueue(browserOp{kind: opGo, entry: r.base + r.at, loc: r.current().loc})
}

func stateEntry(state js.Value) (int, bool) {
	if state.Type() == js.TypeObject && state.Get(stateKey).Type() == js.TypeNumber {
		return state.Get(stateKey).Int(), true
	}
	return 0, false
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

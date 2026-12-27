package navigation

import (
	"context"
	"net/url"

	browser "github.com/chinmay-sawant/own-browser"
	"github.com/chinmay-sawant/own-browser/internal/policy"
)

// Entry holds the final response URL and the document's effective link base.
type Entry struct {
	URL, Base   *url.URL
	Title, HTML string
	BaseHTML    string
	RawHTML     string
	Scroll      int
	Status      int
	Embedded    bool
	Fixture     browser.ScriptFixture
	DocumentID  uint64
	State       string
	// Forms describes the page's forms, which the shell submits itself.
	Forms []Form
	// Videos describes HTML5 <video> elements discovered on the page.
	Videos []VideoSpec
	// NewTabLinks holds the addresses of links with target="_blank".
	NewTabLinks map[string]bool
	// CSP holds the parsed Content-Security-Policy for the document, if any.
	CSP *policy.CSPPolicy
	// Security records the browser's trusted security indicator for the document.
	Security policy.SecurityIndicator
}

// Form is one form of a static page.
type Form struct {
	Action *url.URL
	Method string // "get" or "post"
	Fields []FormField
}

// FormField is one control of a form. ID names the control on the page.
type FormField struct {
	ID, Name, Type, Value string
	Checked, Disabled     bool
}

// The shell and loaders may edit their URL copies without rewriting history.
func (e Entry) clone() Entry {
	if e.URL != nil {
		u := *e.URL
		e.URL = &u
	}
	if e.Base != nil {
		base := *e.Base
		e.Base = &base
	}
	return e
}

// History belongs to one tab's event loop. A new provisional load leaves the
// displayed document and traversal cursor intact until Commit succeeds.
type History struct {
	entries []Entry
	index   int
	nextID  uint64
	load    *load
}

type load struct {
	id     uint64
	reload bool
	cancel context.CancelFunc
	done   <-chan struct{}
}

func (h *History) Current() (Entry, bool) { return h.Peek(0) }

// Peek lets the shell prepare a page before committing a traversal with Move.
func (h *History) Peek(delta int) (Entry, bool) {
	target := h.index + delta
	if target < 0 || target >= len(h.entries) {
		return Entry{}, false
	}
	return h.entries[target].clone(), true
}

func (h *History) CanBack() bool    { return h.index > 0 }
func (h *History) CanForward() bool { return h.index+1 < len(h.entries) }

// Move saves the outgoing scroll offset and restores a committed document.
func (h *History) Move(delta, scroll int) (Entry, bool) {
	entry, ok := h.Peek(delta)
	if delta == 0 || !ok {
		return Entry{}, false
	}
	h.Stop()
	h.entries[h.index].Scroll = scroll
	h.index += delta
	return entry, true
}

// Begin returns a context for the request only. Commit, Stop or a newer
// navigation cancels it. Give committed documents their own lifetime.
func (h *History) Begin(parent context.Context, reload bool) (context.Context, uint64) {
	h.Stop()
	h.nextID++
	ctx, cancel := context.WithCancel(parent)
	h.load = &load{id: h.nextID, reload: reload, cancel: cancel, done: ctx.Done()}
	return ctx, h.nextID
}

func (h *History) Pending() bool {
	if h.load == nil {
		return false
	}
	select {
	case <-h.load.done:
		return false
	default:
		return true
	}
}

// Accepts guards both success and error delivery, even if a worker enqueued
// its result before cancellation.
func (h *History) Accepts(id uint64) bool {
	return h.Pending() && h.load.id == id
}

func (h *History) Stop() {
	if h.load != nil {
		h.load.cancel()
		h.load = nil
	}
}

func (h *History) Commit(id uint64, entry Entry, previousScroll int) bool {
	if !h.Accepts(id) {
		return false
	}
	if entry.Fixture.Trusted() {
		entry.DocumentID = id
	}
	reload := h.load.reload
	h.Stop()
	if reload && len(h.entries) > 0 {
		h.entries[h.index] = entry.clone()
	} else {
		h.push(entry, previousScroll)
	}
	for i := range h.entries {
		if i == h.index {
			continue
		}
		h.entries[i].RawHTML = ""
		h.entries[i].BaseHTML = ""
	}
	return true
}

func (h *History) push(entry Entry, previousScroll int) {
	if len(h.entries) > 0 {
		h.entries[h.index].Scroll = previousScroll
		clear(h.entries[h.index+1:])
		h.entries = h.entries[:h.index+1]
	}
	h.entries = append(h.entries, entry.clone())
	h.index = len(h.entries) - 1
}

// Fragment handles same-document anchor navigation without a request.
// Repeating an anchor scrolls to it again without creating a duplicate entry.
func (h *History) Fragment(target *url.URL, previousScroll, targetScroll int) (Entry, bool) {
	if len(h.entries) == 0 || !SameDocument(h.entries[h.index].URL, target) {
		return Entry{}, false
	}
	h.Stop()
	entry := h.entries[h.index]
	if entry.URL.Fragment == target.Fragment {
		h.entries[h.index].Scroll = targetScroll
	} else {
		entry.URL = target
		entry.Scroll = targetScroll
		h.push(entry, previousScroll)
	}
	return h.Current()
}

// ChangeState updates same-document history without creating a new loader or VM.
func (h *History) ChangeState(u *url.URL, state string, replace bool, scroll int) bool {
	entry, ok := h.Current()
	if !ok || u == nil || entry.URL == nil || entry.URL.Scheme != u.Scheme || entry.URL.Host != u.Host || u.User != nil {
		return false
	}
	entry.URL, entry.Base, entry.State, entry.Scroll = u, u, state, scroll
	if replace {
		h.entries[h.index] = entry.clone()
	} else {
		h.push(entry, scroll)
	}
	return true
}

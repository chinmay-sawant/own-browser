package navigation

import (
	"context"
	"net/url"
	"reflect"
	"testing"
)

func address(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func entry(t *testing.T, title string) Entry {
	t.Helper()
	u := address(t, "https://a.test/"+title)
	return Entry{URL: u, Base: u, Title: title, HTML: "<h1>" + title + "</h1>"}
}

func visit(t *testing.T, h *History, title string, scroll int) {
	t.Helper()
	_, id := h.Begin(t.Context(), false)
	if !h.Commit(id, entry(t, title), scroll) {
		t.Fatal("failed to commit", title)
	}
}

func TestLateResponse(t *testing.T) {
	var h History
	slow, first := h.Begin(t.Context(), false)
	queued := make(chan uint64, 1)
	queued <- first
	_, second := h.Begin(t.Context(), false)
	if slow.Err() == nil || second <= first || h.Accepts(first) {
		t.Fatal("superseded request still active")
	}
	notes := entry(t, "notes")
	if !h.Commit(second, notes, 0) || h.Pending() {
		t.Fatal("new request did not commit")
	}
	if h.Commit(<-queued, entry(t, "late"), 0) || h.Commit(second, entry(t, "duplicate"), 0) {
		t.Fatal("accepted a superseded or duplicate response")
	}
	if got, ok := h.Current(); !ok || !reflect.DeepEqual(got, notes) || h.CanBack() {
		t.Fatalf("late response changed current entry: %+v", got)
	}
}

func TestLateFailure(t *testing.T) {
	var h History
	_, first := h.Begin(t.Context(), false)
	visit(t, &h, "notes", 0)
	if h.Accepts(first) {
		t.Fatal("stale error can replace the current page")
	}
	_, next := h.Begin(t.Context(), false)
	if h.Accepts(first) || !h.Accepts(next) {
		t.Fatal("late error can cancel a different pending load")
	}
	h.Stop()
	if got, ok := h.Current(); !ok || got.Title != "notes" || h.CanBack() {
		t.Fatalf("failed request displaced Notes: %+v", got)
	}
}

func TestStopBeforeDelivery(t *testing.T) {
	var h History
	visit(t, &h, "reader", 0)
	ctx, id := h.Begin(t.Context(), false)
	queued := make(chan uint64, 1)
	queued <- id
	h.Stop()
	h.Stop()
	if ctx.Err() == nil || h.Pending() || h.Commit(<-queued, entry(t, "late"), 0) {
		t.Fatal("Stop did not invalidate the queued request")
	}
	if got, _ := h.Current(); got.Title != "reader" {
		t.Fatalf("Stop discarded the previous page: %+v", got)
	}
}

func TestHistoryTraversal(t *testing.T) {
	var h History
	if _, ok := h.Current(); ok || h.Pending() || h.Accepts(0) || h.CanBack() || h.CanForward() {
		t.Fatal("unexpected initial history")
	}
	visit(t, &h, "A", 0)
	visit(t, &h, "B", 45)
	if !h.CanBack() || h.CanForward() {
		t.Fatal("unexpected traversal at B")
	}
	if _, ok := h.Move(1, 99); ok {
		t.Fatal("advanced beyond B")
	}
	slow, _ := h.Begin(t.Context(), false)
	if a, ok := h.Move(-1, 8); !ok || a.Title != "A" || a.Scroll != 45 || slow.Err() == nil {
		t.Fatalf("Back failed to restore A or stop the load: %+v", a)
	}
	if h.CanBack() || !h.CanForward() {
		t.Fatal("unexpected traversal at A")
	}
	if b, ok := h.Move(1, 26); !ok || b.Title != "B" || b.Scroll != 8 {
		t.Fatalf("Forward did not restore B: %+v", b)
	}
	h.Move(-1, 0)
	visit(t, &h, "C", 31)
	if h.CanForward() {
		t.Fatal("forward branch survived new navigation")
	}
	if a, ok := h.Move(-1, 0); !ok || a.Title != "A" || a.Scroll != 31 {
		t.Fatalf("expected A immediately before C, got %+v", a)
	}
	if c, ok := h.Move(1, 0); !ok || c.Title != "C" {
		t.Fatalf("expected C after A, got %+v", c)
	}
}

func TestReloadReplacesOnlyCurrent(t *testing.T) {
	var h History
	visit(t, &h, "A", 0)
	visit(t, &h, "B", 12)
	h.Move(-1, 38)
	_, id := h.Begin(t.Context(), true)
	next := entry(t, "A")
	next.Title = "reloaded"
	next.Scroll = 15
	if !h.Commit(id, next, 12) || h.Pending() || h.CanBack() || !h.CanForward() {
		t.Fatal("reload changed traversal bounds")
	}
	if a, _ := h.Current(); !reflect.DeepEqual(a, next) {
		t.Fatalf("reload lost new content: %+v", a)
	}
	if b, _ := h.Move(1, 0); b.Title != "B" || b.Scroll != 38 {
		t.Fatalf("reload lost forward entry: %+v", b)
	}
}

func TestFragment(t *testing.T) {
	var h History
	original := entry(t, "reader")
	original.Embedded = true
	_, id := h.Begin(t.Context(), false)
	h.Commit(id, original, 0)
	if _, ok := h.Fragment(address(t, "https://a.test/reader?q=1#heading"), 0, 0); ok {
		t.Fatal("query change reused a document")
	}
	target := address(t, "https://a.test/reader#heading")
	got, ok := h.Fragment(target, 230, 16)
	if !ok || got.URL.Fragment != "heading" || got.Scroll != 16 || got.HTML != original.HTML || !got.Embedded {
		t.Fatalf("bad fragment entry: %+v", got)
	}
	if got.Base.String() != original.Base.String() || h.Pending() {
		t.Fatal("fragment changed base URL or started a load")
	}
	if _, ok := h.Fragment(target, 32, 16); !ok {
		t.Fatal("repeated anchor should remain local")
	}
	if previous, ok := h.Move(-1, 17); !ok || previous.Scroll != 230 || previous.URL.Fragment != "" || h.CanBack() {
		t.Fatalf("Back from repeated anchor did not restore the original page: %+v", previous)
	}
	if forward, _ := h.Move(1, 0); forward.URL.Fragment != "heading" || forward.Scroll != 17 {
		t.Fatalf("Forward lost fragment: %+v", forward)
	}
}

func TestPeekLeavesHistoryIntact(t *testing.T) {
	var h History
	a := entry(t, "A")
	a.Status = 404
	_, id := h.Begin(t.Context(), false)
	h.Commit(id, a, 0)
	a.URL.Path = "/changed"
	visit(t, &h, "B", 54)

	_, pending := h.Begin(t.Context(), false)
	preview, ok := h.Peek(-1)
	if !ok || preview.Status != 404 || preview.URL.Path != "/A" || preview.Scroll != 54 {
		t.Fatalf("preview = %+v", preview)
	}
	preview.Base.Path = "/edited"
	preview.URL.Path = "/edited"
	if current, _ := h.Current(); current.Title != "B" || !h.Accepts(pending) {
		t.Fatalf("preview changed the active navigation: %+v", current)
	}
	if restored, _ := h.Move(-1, 30); restored.Base.Path != "/A" || restored.URL.Path != "/A" {
		t.Fatalf("preview rewrote committed URLs: %+v", restored)
	}
}

func TestParentCancellation(t *testing.T) {
	var h History
	parent, cancel := context.WithCancel(t.Context())
	_, id := h.Begin(parent, false)
	cancel()
	if h.Pending() || h.Accepts(id) || h.Commit(id, entry(t, "stale"), 0) {
		t.Fatal("parent cancellation did not invalidate pending work")
	}
	if _, ok := h.Current(); ok {
		t.Fatal("a cancelled request entered history")
	}
}

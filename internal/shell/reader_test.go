package shell

import (
	"bytes"
	"context"
	"errors"
	"image"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
	"github.com/hajimehoshi/ebiten/v2"
)

func newReader(t *testing.T) *reader {
	t.Helper()
	r := &reader{ctx: t.Context(), width: 960, height: 640, focused: -1, results: make(chan result, 1)}
	t.Cleanup(r.history.Stop)
	return r
}

func paintText(r *reader) string {
	var b strings.Builder
	for _, op := range r.page.Probe().Display().Ops {
		if op.Kind == ownframe.DisplayOpText {
			b.WriteString(op.Text)
		}
	}
	return b.String()
}

func (r *reader) loadTest(t *testing.T, path, source string) {
	t.Helper()
	u, err := navigation.Parse("https://a.test" + path)
	if err != nil {
		t.Fatal(err)
	}
	_, id := r.history.Begin(t.Context(), false)
	r.finish(result{id: id, entry: navigation.Entry{URL: u, Base: u, HTML: source, Title: path}})
	if r.message != "" {
		t.Fatal(r.message)
	}
}

func TestLateResponse(t *testing.T) {
	r := newReader(t)
	// Match the two consecutive IDs in the phase 2 delayed-response trace.
	for range 40 {
		r.history.Begin(t.Context(), false)
	}
	_, slow := r.history.Begin(t.Context(), false)
	release := make(chan struct{})
	done := make(chan result, 1)
	go func() {
		<-release
		done <- result{id: slow, entry: navigation.Entry{URL: &url.URL{Scheme: "https", Host: "a.test", Path: "/slow"}, HTML: "<h1>Late</h1>"}}
	}()
	r.loadTest(t, "/notes/index.html", "<h1>Notes</h1>")
	before := r.page
	pixels := before.Probe().PNG()
	close(release)
	r.finish(<-done)
	after := r.page.Probe().PNG()
	if err := os.WriteFile(filepath.Join(t.ArtifactDir(), "after-late.png"), after, 0600); err != nil {
		t.Fatal(err)
	}
	if len(pixels) == 0 || !bytes.Equal(pixels, after) {
		t.Fatal("late result changed rendered pixels")
	}
	entry, _ := r.history.Current()
	if r.page != before || paintText(r) != "Notes" || entry.Title != "/notes/index.html" || entry.URL.Path != entry.Title || r.history.CanBack() {
		t.Fatalf("stale result changed page: %+v", entry)
	}
	t.Logf("ignored request %d after %d committed %s, first entry, scroll=%d", slow, slow+1, entry.URL.Path, r.scroll)
}

func TestLateFailure(t *testing.T) {
	r := newReader(t)
	_, id := r.history.Begin(t.Context(), false)
	r.loadTest(t, "/notes", "<p>New</p>")
	r.finish(result{id: id, err: context.DeadlineExceeded})
	if r.message != "" || paintText(r) != "New" {
		t.Fatal("late timeout replaced new content")
	}
}

func TestStopBeforeDelivery(t *testing.T) {
	r := newReader(t)
	r.loadTest(t, "/original", "<p>Original</p>")
	_, id := r.history.Begin(t.Context(), false)
	r.results <- result{id: id, err: errors.New("stopped")}
	r.command(reload)
	r.finish(<-r.results)
	if r.message != "" || paintText(r) != "Original" {
		t.Fatal("stopped request changed the page")
	}
}

type fakeLoader func(*url.URL) (resource.Response, error)

func (f fakeLoader) Load(_ context.Context, u *url.URL) (resource.Response, error) {
	return f(u)
}

func deliver(t *testing.T, r *reader) {
	t.Helper()
	select {
	case res := <-r.results:
		r.finish(res)
		e, _ := r.history.Current()
		if e.URL != nil {
			t.Logf("request=%d path=%s title=%q scroll=%d back=%t forward=%t", res.id, e.URL.Path, e.Title, r.scroll, r.history.CanBack(), r.history.CanForward())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing delivery")
	}
}

func clickLink(t *testing.T, r *reader, href string) {
	t.Helper()
	for _, l := range r.links {
		if l.href != href {
			continue
		}
		rect := r.bounds(l)
		pt := rect.Min.Add(rect.Size().Div(2))
		if !pt.In(image.Rect(0, 0, r.width, r.height)) {
			t.Fatalf("link outside viewport: %v", rect)
		}
		r.click(pt.X, pt.Y+barHeight)
		return
	}
	t.Fatalf("link %q missing: %v", href, r.links)
}

func TestReaderNavigation(t *testing.T) {
	r := newReader(t)
	r.submit(homeURL)
	deliver(t, r)
	if r.address.value != "https://a.test/book/index.html" || r.history.CanBack() {
		t.Fatal(r.address.value)
	}
	r.resize(480, 640)
	r.setScroll(48)
	clickLink(t, r, "next.html")
	deliver(t, r)
	e, _ := r.history.Current()
	if e.Title != "Chapter two" || e.Base.Path != "/notes/" || r.scroll != 0 {
		t.Fatal(e.Title, e.Base, r.scroll)
	}
	r.click(64, 26)
	if r.scroll != 48 || !r.history.CanForward() {
		t.Fatal("back did not restore scroll")
	}
	r.click(100, 26)
	if r.scroll != 0 || r.history.CanForward() {
		t.Fatal("forward did not restore second page")
	}
	clickLink(t, r, "index.html")
	deliver(t, r)
	if r.address.value != "https://a.test/notes/index.html" {
		t.Fatal("incorrect base", r.address.value)
	}
	r.command(back)
	r.command(back)
	r.setScroll(9999)
	clickLink(t, r, "#heading")
	if r.history.Pending() || !strings.HasSuffix(r.address.value, "#heading") || r.scroll != 40 || r.history.CanForward() {
		t.Fatal("fragment did not branch", r.address.value, r.scroll)
	}
	r.command(back)
	if r.scroll <= 40 {
		t.Fatal("fragment back lost scroll")
	}
}

func TestRemoteDocumentIsInert(t *testing.T) {
	r := newReader(t)
	calls := 0
	r.client = fakeLoader(func(u *url.URL) (resource.Response, error) {
		calls++
		return resource.Response{URL: u, Status: 200, Body: `<template><base href="https://wrong.test/"></template>
  <base href="javascript:void(0)"><base href="/articles/">
  <button data-action="home" onclick="inc()">Increment</button><p id="count">0</p>
  <input type="file"><iframe src="https://a.test/start"></iframe><object data="fake"></object>
  <script>document.getElementById("count").textContent = "1"</script>
  <a href="javascript:inc()">Run</a><a href="https://a.test/start">Demo</a>`}, nil
	})
	r.submit("https://public.test/")
	deliver(t, r)
	e, _ := r.history.Current()
	if e.Base.Path != "/articles/" {
		t.Errorf("wrong base: %s", e.Base)
	}
	for _, bad := range []string{"onclick", "script", "data-action", "<input", "iframe", "object"} {
		if strings.Contains(e.HTML, bad) {
			t.Errorf("unexpected %s", bad)
		}
	}
	if len(r.links) != 1 || !strings.Contains(paintText(r), "0") {
		t.Fatal("unexpected active document", r.links, paintText(r))
	}
	r.follow(r.links[0].href)
	deliver(t, r)
	e, _ = r.history.Current()
	if e.Embedded || calls != 2 {
		t.Fatal("untrusted page selected fixture loader")
	}
}

func TestFragmentNoFetch(t *testing.T) {
	r := newReader(t)
	count := 0
	r.client = fakeLoader(func(u *url.URL) (resource.Response, error) {
		count++
		return resource.Response{URL: u, Status: 200, Body: `<a href="#target">Jump</a><div style="height:900px"></div><p id="target">Target</p>`}, nil
	})
	r.submit("https://public.test/")
	deliver(t, r)
	page := r.page
	clickLink(t, r, "#target")
	if r.page != page || r.scroll == 0 || r.history.Pending() || count != 1 {
		t.Fatal("expected same-document scroll")
	}
}

func TestAddressEditWhileLoading(t *testing.T) {
	r := newReader(t)
	r.submit(homeURL)
	r.editAddress()
	r.address.insert("https://new.test/")
	deliver(t, r)
	e, _ := r.history.Current()
	if r.address.value != "https://new.test/" || e.URL.Host != "a.test" || !r.address.active {
		t.Fatal("edit or origin lost")
	}
	r.blur()
	if r.address.value != e.URL.String() {
		t.Fatal("committed address was not restored")
	}
}

func TestLoadErrorAnd404(t *testing.T) {
	r := newReader(t)
	r.client = fakeLoader(func(u *url.URL) (resource.Response, error) {
		switch u.Path {
		case "/missing":
			return resource.Response{URL: u, Status: 404, Body: "<h1>Missing</h1>"}, nil
		case "/bad":
			return resource.Response{}, resource.ErrMIME
		default:
			return resource.Response{}, resource.ErrConnection
		}
	})
	r.submit("https://public.test/missing")
	deliver(t, r)
	if r.message != "HTTP 404" || paintText(r) != "Missing" {
		t.Fatal("unreadable server error")
	}
	for _, tc := range []struct {
		path string
		err  error
	}{{"/bad", resource.ErrMIME}, {"/error", resource.ErrConnection}} {
		r.editAddress()
		r.address.insert("https://public.test" + tc.path)
		r.submit(r.address.value)
		deliver(t, r)
		if r.message != tc.err.Error() || paintText(r) != "Missing" || r.history.CanBack() || r.address.value != "https://public.test/missing" {
			t.Errorf("failed visit changed visible state: %s %s", r.address.value, r.message)
		}
	}
}

func TestViewportBoundary(t *testing.T) {
	r := newReader(t)
	r.submit(homeURL)
	deliver(t, r)
	// Place the link directly behind the Reload button, in window coordinates.
	r.setScroll(195)
	if r.linkAt(image.Pt(56, -1)) != -1 {
		t.Fatal("accepted point above content")
	}
	r.click(64, 26)
	if r.history.Pending() {
		t.Fatal("toolbar click triggered covered link")
	}
	r.click(136, 26)
	if !r.history.Pending() {
		t.Fatal("reload did not start")
	}
	deliver(t, r)
	if r.history.CanBack() || r.scroll != 195 || r.address.value != "https://a.test/book/index.html" {
		t.Fatal("page link fired through reload")
	}
	r.click(136, 26)
	r.click(136, 26)
	if r.history.Pending() {
		t.Fatal("stop did not cancel reload")
	}
}

func TestEditor(t *testing.T) {
	var e editor
	e.set("aπb")
	e.edit(ebiten.KeyArrowLeft)
	e.edit(ebiten.KeyBackspace)
	e.insert("ü")
	if e.value != "aüb" || e.cursor != 3 {
		t.Fatal(e)
	}
	e.selected = true
	e.edit(ebiten.KeyDelete)
	if e.value != "" || e.cursor != 0 {
		t.Fatal(e)
	}
}

func TestCoveredLink(t *testing.T) {
	r := newReader(t)
	r.submit("https://a.test/book/next.html")
	deliver(t, r)
	var notes image.Rectangle
	for _, l := range r.links {
		if l.href == "index.html" {
			notes = l.bounds
		}
	}
	if notes.Empty() {
		t.Fatal("missing notes link")
	}
	r.setScroll(notes.Min.Y - 8)
	r.click(notes.Min.X+5, barHeight+14)
	if r.history.Pending() {
		t.Fatal("followed a link hidden beneath the fixed banner")
	}
}

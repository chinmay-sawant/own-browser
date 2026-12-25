package shell

import (
	"testing"
	"time"

	"github.com/chinmay-sawant/ownframe"
)

func TestHostClicksAndLinks(t *testing.T) {
	h := newBrowserHost(t.Context(), RunOptions{Perf: true, WindowControl: true})
	t.Cleanup(h.close)

	page, err := ownframe.NewWithOptions(ownframe.Config{
		Title:       "Own Browser",
		HTML:        h.composeHTML("", ""),
		StaticHTML:  true,
		Width:       1280,
		Height:      720,
		RetainState: true,
		Theme:       "html {color-scheme: only light !important; min-height: 100vh}",
	})
	if err != nil {
		t.Fatal(err)
	}
	h.page = page
	page.Handle(ownframe.Handlers{
		Click:    h.onClick,
		Submit:   h.onSubmit,
		KeyDown:  h.onKeyDown,
		OpenLink: h.onOpenLink,
	})

	// Load embedded start page.
	h.submit(homeURL)
	select {
	case res := <-h.results:
		h.finish(t.Context(), res)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out loading start page")
	}

	// Verify DevTools button is hit-testable and toggles DevTools.
	devBox, ok := page.BoxByID("ob-dev")
	if !ok {
		t.Fatal("missing #ob-dev box")
	}
	if page.Window().DevTools() {
		t.Fatal("expected DevTools off initially")
	}
	if err := page.Click(t.Context(), devBox.X+devBox.W/2, devBox.Y+devBox.H/2); err != nil {
		t.Fatalf("click #ob-dev: %v", err)
	}
	if !page.Window().DevTools() {
		t.Fatal("clicking #ob-dev did not toggle DevTools on")
	}

	// Verify clicking relative link "Read chapter two" navigates to /book/next.html.
	links, _ := targets(page)
	var nextLink *link
	for i := range links {
		if links[i].href == "https://a.test/book/next.html" {
			nextLink = &links[i]
			break
		}
	}
	if nextLink == nil {
		t.Fatalf("missing resolved https://a.test/book/next.html link in %+v", links)
	}
	cx := float64(nextLink.bounds.Min.X+nextLink.bounds.Max.X) / 2
	cy := float64(nextLink.bounds.Min.Y+nextLink.bounds.Max.Y) / 2
	if err := page.Click(t.Context(), cx, cy); err != nil {
		t.Fatalf("click next link: %v", err)
	}
	select {
	case res := <-h.results:
		h.finish(t.Context(), res)
	case <-time.After(3 * time.Second):
		t.Fatal("clicking #next did not trigger navigation")
	}
	if cur, ok := h.history.Current(); !ok || cur.URL.Path != "/book/next.html" {
		t.Fatalf("expected /book/next.html after clicking #next, got %+v", cur)
	}

	// Verify clicking the Demo bookmark (#ob-bm-0) navigates back to /book/index.html.
	bmBox, ok := page.BoxByID("ob-bm-0")
	if !ok {
		t.Fatal("missing #ob-bm-0 bookmark box")
	}
	if err := page.Click(t.Context(), bmBox.X+bmBox.W/2, bmBox.Y+bmBox.H/2); err != nil {
		t.Fatalf("click #ob-bm-0: %v", err)
	}
	select {
	case res := <-h.results:
		h.finish(t.Context(), res)
	case <-time.After(3 * time.Second):
		t.Fatal("clicking #ob-bm-0 did not trigger navigation")
	}
	if cur, ok := h.history.Current(); !ok || cur.URL.Path != "/book/index.html" {
		t.Fatalf("expected /book/index.html after clicking Demo bookmark, got %+v", cur)
	}
}

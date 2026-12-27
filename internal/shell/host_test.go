package shell

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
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

func TestHostTallWikipediaAndResizeNoBitmapCrash(t *testing.T) {
	h := newBrowserHost(t.Context(), RunOptions{Perf: true, WindowControl: true})
	t.Cleanup(h.close)

	page, err := ownframe.NewWithOptions(ownframe.Config{
		Title:       "Own Browser",
		HTML:        h.composeHTML("", ""),
		StaticHTML:  true,
		Width:       880,
		Height:      720,
		RetainState: true,
		Theme:       render.DefaultTheme,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.page = page

	// Simulate a tall Wikipedia article (>64MP at 1280px and 1920px wide) with:
	// - inline background-attachment: fixed !important (infobox checkerboard)
	// - external/style data-URI mask-image on a z-index: 3 icon
	// - an unreplayable filter: drop-shadow(...)
	rawHTML := `<!doctype html><html><head><title>Portable Network Graphics</title><style>
.vector-icon {
  position: relative;
  z-index: 3;
  width: 18px;
  height: 18px;
  background-color: #202122;
  mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='20' height='20'%3E%3Ccircle cx='10' cy='10' r='8'/%3E%3C/svg%3E");
}
.drop { filter: drop-shadow(2px 2px 4px black); }
.tall { height: 60000px; }
</style></head><body>
<span class="vector-icon"></span>
<div class="drop" style="background-color: #fff; background-image: linear-gradient(45deg, #eee 25%, transparent 25%); background-attachment: fixed !important; width: 280px; height: 210px;">Checkerboard</div>
<div class="tall"><p>Portable Network Graphics</p></div>
</body></html>`

	u, _ := url.Parse("https://en.wikipedia.org/wiki/Portable_Network_Graphics")
	entry, disc, err := staticDocument(resource.Response{URL: u, Status: 200, Body: rawHTML}, false)
	if err != nil {
		t.Fatalf("staticDocument: %v", err)
	}
	h.showEntry(t.Context(), entry, disc)

	if h.page.Probe().Display() == nil {
		t.Fatal("expected vector Display() after showEntry, got nil (bitmap fallback)")
	}
	if h.page.Probe().Image() != nil {
		t.Fatal("expected nil fallback Image() after showEntry")
	}

	// Simulate closing DevTools (880 -> 1280) and maximizing (1280 -> 1920),
	// where 1280*60000=76.8MP and 1920*60000=115.2MP both exceed 67,108,864 px.
	// OwnFrame's window loop calls Redraw on resize; it must never error.
	for _, size := range [][2]int{{1280, 720}, {1920, 1080}, {880, 720}} {
		h.page.SetSize(size[0], size[1])
		if err := h.page.Redraw(t.Context()); err != nil {
			t.Fatalf("Redraw at %dx%d failed: %v", size[0], size[1], err)
		}
		if h.page.Probe().Display() == nil {
			t.Fatalf("expected vector Display() at %dx%d, got nil", size[0], size[1])
		}
	}

	// Verify tab switching away and back preserves vector rendering without error.
	tab1ID := h.Tab.ID
	h.OpenNewTab(t.Context())
	if !h.SwitchToTab(t.Context(), tab1ID) {
		t.Fatal("SwitchToTab back to Wikipedia tab failed")
	}
	h.page.SetSize(1280, 720)
	if err := h.page.Redraw(t.Context()); err != nil {
		t.Fatalf("Redraw after tab switch failed: %v", err)
	}
	if h.page.Probe().Display() == nil {
		t.Fatal("expected vector Display() after switching back to tall tab")
	}
}

func TestStaticDocumentDataURIImagesAndInlineMaskIcons(t *testing.T) {
	rawHTML := `<!doctype html><html><head><title>Icons</title></head><body>
<img id="svg-img" width="24" height="24" src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='24' height='24'%3E%3Ccircle cx='12' cy='12' r='10' fill='%233366cc'/%3E%3C/svg%3E">
<img id="png-img" width="1" height="1" src="data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==">
<span id="inline-mask" style="display:inline-block;width:20px;height:20px;background-color:#202122;mask-image:url('data:image/svg+xml,%3Csvg xmlns=%22http://www.w3.org/2000/svg%22 width=%2220%22 height=%2220%22%3E%3Crect x=%222%22 y=%222%22 width=%2216%22 height=%2216%22/%3E%3C/svg%3E')"></span>
</body></html>`

	u, _ := url.Parse("https://example.test/icons")
	entry, _, err := staticDocument(resource.Response{URL: u, Status: 200, Body: rawHTML}, false)
	if err != nil {
		t.Fatalf("staticDocument: %v", err)
	}
	if strings.Contains(entry.HTML, "data:image/svg+xml") {
		t.Fatalf("expected SVG data URIs to be rasterized to PNG:\n%s", entry.HTML)
	}
	if count := strings.Count(entry.HTML, "data:image/png;base64,"); count != 3 {
		t.Fatalf("expected 3 PNG data URIs (svg img, png img, inline mask icon), got %d:\n%s", count, entry.HTML)
	}
	if !strings.Contains(entry.HTML, "background-color: transparent") {
		t.Fatalf("expected inline mask icon background-color to be transparent:\n%s", entry.HTML)
	}

	page, err := render.NewSize(t.Context(), entry.HTML, 320, 120)
	if err != nil {
		t.Fatalf("render.NewSize: %v", err)
	}
	if page.Probe().Display() == nil {
		t.Fatal("expected vector Display() for data-URI images and mask icons")
	}
}

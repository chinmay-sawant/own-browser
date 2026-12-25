package shell

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

func newTabUITestHost(t *testing.T, width, height int) *browserHost {
	t.Helper()
	h := newBrowserHost(t.Context(), RunOptions{Perf: true, WindowControl: true})
	t.Cleanup(h.close)

	page, err := ownframe.NewWithOptions(ownframe.Config{
		Title:       "Own Browser",
		HTML:        h.composeHTML("", ""),
		StaticHTML:  true,
		Width:       width,
		Height:      height,
		RetainState: true,
		Theme:       render.DefaultTheme,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.page = page
	page.Handle(h.handlers())
	return h
}

func clickBoxByID(t *testing.T, h *browserHost, id string) {
	t.Helper()
	box, ok := h.page.BoxByID(id)
	if !ok {
		t.Fatalf("missing box #%s", id)
	}
	if box.W <= 0 || box.H <= 0 {
		t.Fatalf("box #%s has degenerate size: %+v", id, box)
	}
	if err := h.page.Click(t.Context(), box.X+box.W/2, box.Y+box.H/2); err != nil {
		t.Fatalf("click #%s at (%.1f, %.1f): %v", id, box.X+box.W/2, box.Y+box.H/2, err)
	}
}

func commitEntry(t *testing.T, h *browserHost, entry navigation.Entry) {
	t.Helper()
	ctx := t.Context()
	_, id := h.history.Begin(ctx, false)
	h.history.Commit(id, entry, 0)
	h.showEntry(ctx, entry, resource.Discovery{})
}

func TestTabStripClickNewSwitchAndClose(t *testing.T) {
	h := newTabUITestHost(t, 1280, 720)

	tab1 := h.ActiveTab()
	if tab1 == nil {
		t.Fatal("expected initial active tab")
	}
	u1, _ := url.Parse("https://alpha.test/page")
	commitEntry(t, h, navigation.Entry{
		URL:    u1,
		Base:   u1,
		Title:  "Alpha Page",
		Status: 200,
		HTML:   "<html><body><p>Alpha</p></body></html>",
	})

	// 1. Click "+" button (#ob-tab-new) to create a new tab.
	clickBoxByID(t, h, "ob-tab-new")
	tab2 := h.ActiveTab()
	if tab2 == nil || tab2.ID == tab1.ID {
		t.Fatalf("expected new active tab after clicking #ob-tab-new, got tab1=%d tab2=%v", tab1.ID, tab2)
	}
	if len(h.Tabs()) != 2 {
		t.Fatalf("expected 2 tabs, got %d", len(h.Tabs()))
	}
	u2, _ := url.Parse("https://beta.test/page")
	commitEntry(t, h, navigation.Entry{
		URL:    u2,
		Base:   u2,
		Title:  "Beta Page",
		Status: 200,
		HTML:   "<html><body><p>Beta</p></body></html>",
	})

	// 2. Click tab1 pill (#ob-tab-<id>) to switch back to tab1.
	clickBoxByID(t, h, fmt.Sprintf("ob-tab-%d", tab1.ID))
	if h.ActiveTab().ID != tab1.ID {
		t.Fatalf("expected active tab %d after clicking tab pill, got %d", tab1.ID, h.ActiveTab().ID)
	}

	// 3. Click tab2 close button (#ob-tab-close-<id>) to close inactive tab2.
	clickBoxByID(t, h, fmt.Sprintf("ob-tab-close-%d", tab2.ID))
	if len(h.Tabs()) != 1 || h.ActiveTab().ID != tab1.ID {
		t.Fatalf("expected only tab1 (%d) remaining, got count=%d active=%d", tab1.ID, len(h.Tabs()), h.ActiveTab().ID)
	}
	if _, ok := h.page.BoxByID(fmt.Sprintf("ob-tab-%d", tab2.ID)); ok {
		t.Fatalf("closed tab %d should no longer be rendered in chrome", tab2.ID)
	}

	// 4. Closing the last remaining tab creates a fresh blank tab so the strip is never empty.
	clickBoxByID(t, h, fmt.Sprintf("ob-tab-close-%d", tab1.ID))
	if len(h.Tabs()) != 1 || h.ActiveTab().ID == tab1.ID || !h.ActiveTab().blank {
		t.Fatalf("expected fresh blank replacement tab after closing last tab, got count=%d active=%+v", len(h.Tabs()), h.ActiveTab())
	}
}

func TestTabStripTitleSanitizationAndTruncation(t *testing.T) {
	h := newTabUITestHost(t, 1280, 720)
	ctx := t.Context()

	xssTitle := `<script>alert("xss")</script> & <b>Bold</b>`
	u1, _ := url.Parse("https://xss.test/")
	commitEntry(t, h, navigation.Entry{
		URL:    u1,
		Base:   u1,
		Title:  xssTitle,
		Status: 200,
		HTML:   "<html><body><p>Safe</p></body></html>",
	})

	longTitle := "A\nVery\tLong   Tab Title That Should Be Truncated Cleanly With An Ellipsis In The Chrome Strip"
	h.OpenNewTab(ctx)
	u2, _ := url.Parse("https://long.test/")
	commitEntry(t, h, navigation.Entry{
		URL:    u2,
		Base:   u2,
		Title:  longTitle,
		Status: 200,
		HTML:   "<html><body><p>Long</p></body></html>",
	})

	composed := h.composeHTML(h.bodyHTML, h.pageCSS)
	if strings.Contains(composed, `<script>alert("xss")</script>`) {
		t.Fatal("raw <script> tag leaked unescaped into tab strip HTML")
	}
	if !strings.Contains(composed, `&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;`) {
		t.Fatalf("expected HTML-escaped tab title in composed chrome")
	}
	if got := sanitizeTabTitle("\r\n\t  \x00  ", maxTabTitleRunes); got != "New Tab" {
		t.Fatalf("expected control-only title to fall back to New Tab, got %q", got)
	}
	short := sanitizeTabTitle(longTitle, maxTabTitleRunes)
	if !strings.HasSuffix(short, "…") || len([]rune(short)) > maxTabTitleRunes {
		t.Fatalf("expected truncated title with ellipsis <= %d runes, got %q (%d runes)", maxTabTitleRunes, short, len([]rune(short)))
	}
}

func TestChromeLayoutNoOverlapNormalAnd200PercentZoom(t *testing.T) {
	h := newTabUITestHost(t, 1280, 720)
	ctx := t.Context()

	// Open 8 tabs with long titles to stress-test horizontal shrinking and overflow.
	for i := 0; i < 8; i++ {
		if i > 0 {
			h.OpenNewTab(ctx)
		}
		u, _ := url.Parse(fmt.Sprintf("https://tab%d.example.test/very/long/path", i+1))
		commitEntry(t, h, navigation.Entry{
			URL:    u,
			Base:   u,
			Title:  fmt.Sprintf("Tab %d — Extraordinarily Long Document Title For Overflow Check", i+1),
			Status: 200,
			HTML:   "<html><body><main><p>Body Content</p></main></body></html>",
		})
	}

	// Test normal desktop width (1280px) and 200% zoom equivalent widths (640px and 480px).
	viewports := []struct {
		name   string
		width  int
		height int
	}{
		{name: "100pct-1280x720", width: 1280, height: 720},
		{name: "200pct-640x360", width: 640, height: 360},
		{name: "200pct-min-480x320", width: 480, height: 320},
	}

	for _, vp := range viewports {
		t.Run(vp.name, func(t *testing.T) {
			h.page.SetSize(vp.width, vp.height)
			if err := h.page.Redraw(ctx); err != nil {
				t.Fatalf("Redraw(%dx%d): %v", vp.width, vp.height, err)
			}

			chromeBox, ok := h.page.BoxByID("ob-chrome")
			if !ok {
				t.Fatal("missing #ob-chrome")
			}
			tabsBox, ok := h.page.BoxByID("ob-tabs")
			if !ok {
				t.Fatal("missing #ob-tabs")
			}
			navBox, ok := h.page.BoxByID("ob-nav")
			if !ok {
				t.Fatal("missing #ob-nav")
			}
			bmBox, ok := h.page.BoxByID("ob-bookmarks")
			if !ok {
				t.Fatal("missing #ob-bookmarks")
			}
			newBtnBox, ok := h.page.BoxByID("ob-tab-new")
			if !ok {
				t.Fatal("missing #ob-tab-new")
			}
			addrBox, ok := h.page.BoxByID("ob-address")
			if !ok {
				t.Fatal("missing #ob-address")
			}

			// 1. Chrome must stay strictly within contentTop (82px).
			if chromeBox.Y+chromeBox.H > float64(contentTop)+0.5 {
				t.Fatalf("chrome height exceeds contentTop (%d): %+v", contentTop, chromeBox)
			}

			// 2. Vertical ordering: #ob-tabs above #ob-nav above #ob-bookmarks, with no overlap.
			if tabsBox.Y+tabsBox.H > navBox.Y+0.5 {
				t.Fatalf("tab strip overlaps nav bar: tabs=%+v nav=%+v", tabsBox, navBox)
			}
			if navBox.Y+navBox.H > bmBox.Y+0.5 {
				t.Fatalf("nav bar overlaps bookmarks bar: nav=%+v bm=%+v", navBox, bmBox)
			}
			if bmBox.Y+bmBox.H > float64(contentTop)+0.5 {
				t.Fatalf("bookmarks bar extends past contentTop (%d): bm=%+v", contentTop, bmBox)
			}

			// 3. New-tab "+" button must remain inside viewport bounds and clickable.
			if newBtnBox.W <= 0 || newBtnBox.H <= 0 || newBtnBox.X+newBtnBox.W > float64(vp.width)+0.5 {
				t.Fatalf("#ob-tab-new clipped or outside viewport (%d): %+v", vp.width, newBtnBox)
			}

			// 4. Address input must stay visible with positive width and not overlap tabs.
			if addrBox.W < 40 || addrBox.H <= 0 {
				t.Fatalf("#ob-address collapsed at %dx%d: %+v", vp.width, vp.height, addrBox)
			}
			if addrBox.Y < tabsBox.Y+tabsBox.H-0.5 {
				t.Fatalf("#ob-address overlaps #ob-tabs: addr=%+v tabs=%+v", addrBox, tabsBox)
			}
		})
	}
}

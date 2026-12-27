package shell

import (
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/ownframe"
)

func newShortcutTestHost(t *testing.T) *browserHost {
	t.Helper()
	h := newBrowserHost(t.Context(), RunOptions{Perf: true, WindowControl: true})
	t.Cleanup(h.close)

	page, err := ownframe.NewWithOptions(ownframe.Config{
		Title:       "Own Browser",
		HTML:        h.composeHTML("", ""),
		StaticHTML:  true,
		Width:       1280,
		Height:      720,
		RetainState: true,
		Theme:       render.DefaultTheme,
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

	h.submit(homeURL)
	select {
	case res := <-h.results:
		h.finish(t.Context(), res)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out loading start page")
	}
	return h
}

func TestShortcutsFocusAddressBar(t *testing.T) {
	ctx := t.Context()
	h := newShortcutTestHost(t)

	cur, ok := h.history.Current()
	if !ok || cur.URL == nil {
		t.Fatal("missing current history entry")
	}
	wantURL := cur.URL.String()

	for _, key := range []string{"ctrl+l", "alt+d", "f6"} {
		t.Run(key, func(t *testing.T) {
			if err := h.page.Form().Focus(ctx, ""); err != nil {
				t.Fatalf("clear focus: %v", err)
			}
			if err := h.onKeyDown(ctx, key); err != nil {
				t.Fatalf("onKeyDown(%q): %v", key, err)
			}
			if got := h.page.Form().FocusID(); got != "ob-address" {
				t.Fatalf("after %q focus = %q, want %q", key, got, "ob-address")
			}
			_, start, end := h.page.Edit().Selection()
			wantLen := len(wantURL)
			if start != 0 || end != wantLen {
				t.Fatalf("after %q selection = (%d, %d), want (0, %d)", key, start, end, wantLen)
			}
		})
	}
}

func TestShortcutsTabsDevToolsAndEscape(t *testing.T) {
	ctx := t.Context()
	h := newShortcutTestHost(t)

	tab1 := h.ActiveTab().ID

	// Ctrl+T opens a new tab.
	if err := h.onKeyDown(ctx, "ctrl+t"); err != nil {
		t.Fatalf("ctrl+t: %v", err)
	}
	if len(h.Tabs()) != 2 {
		t.Fatalf("after ctrl+t tab count = %d, want 2", len(h.Tabs()))
	}
	tab2 := h.ActiveTab().ID
	if tab2 == tab1 {
		t.Fatal("ctrl+t did not activate new tab")
	}

	// Open a third tab so ctrl+1, ctrl+9, ctrl+tab, ctrl+shift+tab are distinct.
	if err := h.onKeyDown(ctx, "ctrl+t"); err != nil {
		t.Fatalf("second ctrl+t: %v", err)
	}
	if len(h.Tabs()) != 3 {
		t.Fatalf("after second ctrl+t tab count = %d, want 3", len(h.Tabs()))
	}
	tab3 := h.ActiveTab().ID

	// Ctrl+1 switches to first tab.
	if err := h.onKeyDown(ctx, "ctrl+1"); err != nil {
		t.Fatalf("ctrl+1: %v", err)
	}
	if h.ActiveTab().ID != tab1 {
		t.Fatalf("after ctrl+1 active tab = %d, want %d", h.ActiveTab().ID, tab1)
	}

	// Ctrl+Tab switches to tab2.
	if err := h.onKeyDown(ctx, "ctrl+tab"); err != nil {
		t.Fatalf("ctrl+tab: %v", err)
	}
	if h.ActiveTab().ID != tab2 {
		t.Fatalf("after ctrl+tab active tab = %d, want %d", h.ActiveTab().ID, tab2)
	}

	// Ctrl+Shift+Tab switches back to tab1.
	if err := h.onKeyDown(ctx, "ctrl+shift+tab"); err != nil {
		t.Fatalf("ctrl+shift+tab: %v", err)
	}
	if h.ActiveTab().ID != tab1 {
		t.Fatalf("after ctrl+shift+tab active tab = %d, want %d", h.ActiveTab().ID, tab1)
	}

	// Ctrl+9 switches to last tab (tab3).
	if err := h.onKeyDown(ctx, "ctrl+9"); err != nil {
		t.Fatalf("ctrl+9: %v", err)
	}
	if h.ActiveTab().ID != tab3 {
		t.Fatalf("after ctrl+9 active tab = %d, want %d", h.ActiveTab().ID, tab3)
	}

	// Ctrl+W closes active tab (tab3) and leaves 2 tabs.
	if err := h.onKeyDown(ctx, "ctrl+w"); err != nil {
		t.Fatalf("ctrl+w: %v", err)
	}
	if len(h.Tabs()) != 2 {
		t.Fatalf("after ctrl+w tab count = %d, want 2", len(h.Tabs()))
	}
	if h.ActiveTab().ID != tab2 {
		t.Fatalf("after closing tab3 active tab = %d, want %d", h.ActiveTab().ID, tab2)
	}

	// Switch back to tab1 (loaded with homeURL) to test F12, Ctrl+Shift+I, and Escape.
	if err := h.onKeyDown(ctx, "ctrl+1"); err != nil {
		t.Fatalf("ctrl+1: %v", err)
	}

	// F12 toggles DevTools on, Ctrl+Shift+I toggles it off.
	if h.page.Window().DevTools() {
		t.Fatal("expected DevTools off initially")
	}
	if err := h.onKeyDown(ctx, "f12"); err != nil {
		t.Fatalf("f12: %v", err)
	}
	if !h.page.Window().DevTools() {
		t.Fatal("f12 did not toggle DevTools on")
	}
	if err := h.onKeyDown(ctx, "ctrl+shift+i"); err != nil {
		t.Fatalf("ctrl+shift+i: %v", err)
	}
	if h.page.Window().DevTools() {
		t.Fatal("ctrl+shift+i did not toggle DevTools off")
	}

	// Escape restores edited address bar value to current URL.
	cur, ok := h.history.Current()
	if !ok || cur.URL == nil {
		t.Fatal("missing current history entry")
	}
	wantURL := cur.URL.String()
	if err := h.page.Form().Focus(ctx, "ob-address"); err != nil {
		t.Fatalf("focus ob-address: %v", err)
	}
	h.addressText = "https://typed-unsent.example"
	h.page.Form().SetFormValue("ob-address", "https://typed-unsent.example")
	if err := h.onKeyDown(ctx, "escape"); err != nil {
		t.Fatalf("escape: %v", err)
	}
	if got := h.page.Form().FormValue("ob-address"); got != wantURL {
		t.Fatalf("after escape ob-address = %q, want %q", got, wantURL)
	}
	if h.addressText != wantURL {
		t.Fatalf("after escape h.addressText = %q, want %q", h.addressText, wantURL)
	}
}

func TestLiveViewSyncStaysOnVectorPathWithBitmapCSS(t *testing.T) {
	ctx := t.Context()
	rawHTML := `<!doctype html><html><head><title>Effects</title><style>
.fx {
  width: 200px;
  height: 80px;
  background: #336699;
  filter: blur(8px);
  backdrop-filter: blur(4px);
  -webkit-backdrop-filter: blur(4px);
  clip-path: circle(50%);
}
</style></head><body>
<div id="box" class="fx">Hello live vector path</div>
</body></html>`

	doc, err := document.Parse(rawHTML)
	if err != nil {
		t.Fatalf("document.Parse: %v", err)
	}
	page, err := render.NewSize(ctx, "<!doctype html><html><head></head><body></body></html>", 800, 600)
	if err != nil {
		t.Fatalf("render.NewSize: %v", err)
	}

	view := render.NewLiveView(page, doc, nil)
	if _, err := view.Sync(ctx); err != nil {
		t.Fatalf("LiveView.Sync: %v", err)
	}
	if page.Probe().Display() == nil {
		t.Fatal("expected vector Display() after LiveView.Sync, got nil (PathBitmap fallback)")
	}
}

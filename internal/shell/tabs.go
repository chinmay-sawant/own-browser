package shell

import (
	"context"
	"net/url"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/script"
	"github.com/chinmay-sawant/own-browser/internal/session"
	"github.com/chinmay-sawant/ownframe"
)

// Tab owns all per-tab browsing state: navigation history, live VM, scroll,
// focus, unsent form input, pending document/asset work, and a stable ID
// independent of display order.
type Tab struct {
	ID          uint64
	history     navigation.History
	live        *livePage
	addressText string
	message     string
	bodyHTML    string
	pageCSS     string
	assetGen    uint64
	assetCancel context.CancelFunc
	docAssets   *docAssets
	videos      map[string]*videoSlot
	videoOrder  []string
	playback    *ytPlayback

	scrollX     int
	scrollY     int
	focusID     string
	formValues  map[string]string
	formChecked map[string]bool
	blank       bool
	// unshown is a page that loaded while the tab was hidden.
	unshown *result
	closed  bool
	hidden  bool
}

func (t *Tab) disposeLive() {
	if t.live != nil {
		if t.live.scriptCancel != nil {
			t.live.scriptCancel()
		}
		t.live.runtime.Dispose()
		t.live = nil
	}
}

func (t *Tab) cancelAssets(page *ownframe.Page) {
	if t.assetCancel != nil {
		t.assetCancel()
		t.assetCancel = nil
	}
	if t.docAssets != nil && page != nil {
		for src := range t.docAssets.images {
			page.SetImage(src, nil)
		}
	}
	t.docAssets = nil
}

func (t *Tab) close(page *ownframe.Page, prof *session.Profile) {
	if t.closed {
		return
	}
	t.closed = true
	t.disposeLive()
	t.cancelAssets(page)
	if t.playback != nil {
		t.playback.surface.Close()
	}
	t.closeVideos(page)
	t.history.Stop()
	t.bodyHTML = ""
	t.pageCSS = ""
	t.unshown = nil
	if prof != nil && prof.Storage != nil {
		prof.Storage.ClearSessionTab(prof.ID, t.ID)
	}
}

// Title returns a short display label for the tab strip.
func (t *Tab) Title() string {
	if cur, ok := t.history.Current(); ok {
		if cur.Title != "" {
			return cur.Title
		}
		if cur.URL != nil && cur.URL.Host != "" {
			return cur.URL.Host
		}
	}
	if t.blank || t.addressText == "" {
		return "New Tab"
	}
	return t.addressText
}

func (h *browserHost) allocTab(blank bool) *Tab {
	h.nextTabID++
	t := &Tab{
		ID:          h.nextTabID,
		formValues:  make(map[string]string),
		formChecked: make(map[string]bool),
		blank:       blank,
	}
	if !blank {
		t.addressText = homeURL
	}
	return t
}

func (h *browserHost) tabByID(id uint64) (*Tab, int) {
	for i, t := range h.tabs {
		if t.ID == id {
			return t, i
		}
	}
	return nil, -1
}

// ActiveTab returns the currently displayed tab.
func (h *browserHost) ActiveTab() *Tab { return h.Tab }

// Tabs returns a snapshot of the current tabs in display order.
func (h *browserHost) Tabs() []*Tab {
	out := make([]*Tab, len(h.tabs))
	copy(out, h.tabs)
	return out
}

// OpenNewTab creates a blank tab, makes it active, and focuses the address bar.
func (h *browserHost) OpenNewTab(ctx context.Context) *Tab {
	if h.Tab != nil {
		h.pauseTabVideos(h.Tab)
		h.saveTabUIState(h.Tab)
		h.Tab.hidden = true
	}
	t := h.allocTab(true)
	h.tabs = append(h.tabs, t)
	h.activeIdx = len(h.tabs) - 1
	h.Tab = t
	t.hidden = false
	t.focusID = "ob-address"

	if h.page != nil {
		h.renderComposed(ctx)
		h.page.Form().SetFormValue("ob-address", "")
		h.page.Scroll().SetScrollOffset(0, 0)
		_ = h.page.Form().Focus(ctx, "ob-address")
	}
	h.scheduleFrame()
	return t
}

// SwitchToTab activates the tab with the given stable ID, preserving the
// outgoing tab's scroll, focus, and unsent input, and restoring the target
// tab without replaying scripts.
func (h *browserHost) SwitchToTab(ctx context.Context, tabID uint64) bool {
	target, idx := h.tabByID(tabID)
	if target == nil || target.closed {
		return false
	}
	if h.Tab == target {
		return true
	}
	if h.Tab != nil && !h.Tab.closed {
		h.pauseTabVideos(h.Tab)
		h.saveTabUIState(h.Tab)
		h.Tab.hidden = true
	}
	h.activeIdx = idx
	h.Tab = target
	target.hidden = false

	h.restoreTabUIState(ctx, target)
	h.scheduleFrame()
	return true
}

// NextTab switches to the next tab in display order (wrapping around).
func (h *browserHost) NextTab(ctx context.Context) {
	if len(h.tabs) <= 1 {
		return
	}
	nextIdx := (h.activeIdx + 1) % len(h.tabs)
	h.SwitchToTab(ctx, h.tabs[nextIdx].ID)
}

// PrevTab switches to the previous tab in display order (wrapping around).
func (h *browserHost) PrevTab(ctx context.Context) {
	if len(h.tabs) <= 1 {
		return
	}
	prevIdx := (h.activeIdx - 1 + len(h.tabs)) % len(h.tabs)
	h.SwitchToTab(ctx, h.tabs[prevIdx].ID)
}

// CloseTab cancels all pending work for tabID, disposes its VM, clears its
// sessionStorage, removes it from the strip, and switches to an adjacent tab
// if it was active.
func (h *browserHost) CloseTab(ctx context.Context, tabID uint64) bool {
	target, idx := h.tabByID(tabID)
	if target == nil {
		return false
	}
	wasActive := h.Tab == target
	target.close(h.page, h.profile)
	if h.sandbox != nil {
		h.sandbox.closeTab(target.ID)
	}
	h.tabs = append(h.tabs[:idx], h.tabs[idx+1:]...)

	if len(h.tabs) == 0 {
		h.Tab = nil
		h.activeIdx = -1
		h.OpenNewTab(ctx)
		return true
	}

	if !wasActive {
		// Keep activeIdx pointing to the same active tab.
		for i, t := range h.tabs {
			if t == h.Tab {
				h.activeIdx = i
				break
			}
		}
		h.syncChrome(ctx)
		return true
	}

	nextIdx := idx
	if nextIdx >= len(h.tabs) {
		nextIdx = len(h.tabs) - 1
	}
	h.activeIdx = nextIdx
	h.Tab = h.tabs[nextIdx]
	h.Tab.hidden = false
	h.restoreTabUIState(ctx, h.Tab)
	h.scheduleFrame()
	return true
}

// CloseActiveTab closes the currently active tab.
func (h *browserHost) CloseActiveTab(ctx context.Context) {
	if h.Tab != nil {
		h.CloseTab(ctx, h.Tab.ID)
	}
}

func (h *browserHost) saveTabUIState(tab *Tab) {
	if tab == nil || h.page == nil {
		return
	}
	tab.scrollX, tab.scrollY = h.page.Scroll().ScrollOffset()
	tab.focusID = h.page.Form().FocusID()
	if addr := h.page.Form().FormValue("ob-address"); addr != "" || tab.blank {
		tab.addressText = addr
	}
	clear(tab.formValues)
	clear(tab.formChecked)
	if p := tab.live; p != nil && !p.runtime.Disposed() {
		doc := p.runtime.Document()
		if doc != nil {
			inputs, _ := doc.Root().QuerySelectorAll("input, textarea, select")
			for _, n := range inputs {
				if box, ok := p.view.Box(n); ok && box.ID != "" {
					typ, _ := n.GetAttribute("type")
					if typ == "checkbox" || typ == "radio" {
						checked := h.page.Form().FormChecked(box.ID)
						tab.formChecked[box.ID] = checked
						n.SetFlag("checked", checked)
					} else {
						val := h.page.Form().FormValue(box.ID)
						tab.formValues[box.ID] = val
						n.SetValue(val)
					}
				}
			}
		}
	}
}

func (h *browserHost) restoreTabUIState(ctx context.Context, tab *Tab) {
	if tab == nil || h.page == nil {
		return
	}
	if res := tab.unshown; res != nil {
		tab.unshown = nil
		h.showEntry(ctx, res.entry, res.disc)
		return
	}
	h.renderComposed(ctx)
	h.restoreTabVideos(ctx, tab)
	h.page.Form().SetFormValue("ob-address", tab.addressText)
	for id, val := range tab.formValues {
		h.page.Form().SetFormValue(id, val)
	}
	for id, checked := range tab.formChecked {
		h.page.Form().SetFormChecked(id, checked)
	}
	h.page.Scroll().SetScrollOffset(tab.scrollX, tab.scrollY)
	focusID := tab.focusID
	if tab.blank && focusID == "" {
		focusID = "ob-address"
	}
	if focusID != "" {
		_ = h.page.Form().Focus(ctx, focusID)
	} else {
		_ = h.page.Form().Focus(ctx, "")
	}
}

// localStorageAdapter adapts session.StorageStore + policy.PersistentKey to script.StorageBackend.
type localStorageAdapter struct {
	store *session.StorageStore
	key   policy.PersistentKey
}

func (a localStorageAdapter) GetItem(k string) (string, bool) { return a.store.GetLocal(a.key, k) }
func (a localStorageAdapter) SetItem(k, v string) error       { return a.store.SetLocal(a.key, k, v) }
func (a localStorageAdapter) RemoveItem(k string) error       { return a.store.RemoveLocal(a.key, k) }
func (a localStorageAdapter) Clear() error                    { return a.store.ClearLocal(a.key) }
func (a localStorageAdapter) Keys() []string                  { return a.store.LocalKeys(a.key) }

// sessionStorageAdapter adapts session.StorageStore + policy.SessionKey to script.StorageBackend.
type sessionStorageAdapter struct {
	store *session.StorageStore
	key   policy.SessionKey
}

func (a sessionStorageAdapter) GetItem(k string) (string, bool) { return a.store.GetSession(a.key, k) }
func (a sessionStorageAdapter) SetItem(k, v string) error       { return a.store.SetSession(a.key, k, v) }
func (a sessionStorageAdapter) RemoveItem(k string) error {
	a.store.RemoveSession(a.key, k)
	return nil
}
func (a sessionStorageAdapter) Clear() error {
	a.store.ClearSession(a.key)
	return nil
}
func (a sessionStorageAdapter) Keys() []string { return a.store.SessionKeys(a.key) }

func (h *browserHost) storageForTab(tab *Tab, pageURL *url.URL) (script.StorageBackend, script.StorageBackend, func() string, func(string) error) {
	if h.profile == nil || pageURL == nil {
		return nil, nil, nil, nil
	}
	origin, err := policy.OriginFromURL(pageURL)
	if err != nil {
		return nil, nil, nil, nil
	}
	var localB, sessionB script.StorageBackend
	if pk, err := h.profile.PersistentKey(origin); err == nil {
		localB = localStorageAdapter{store: h.profile.Storage, key: pk}
	}
	if tab != nil {
		if sk, err := h.profile.SessionKey(tab.ID, origin); err == nil {
			sessionB = sessionStorageAdapter{store: h.profile.Storage, key: sk}
		}
	}
	jar := h.profile.Cookies
	uCopy := *pageURL
	getCookie := func() string {
		if jar == nil {
			return ""
		}
		return jar.DocumentCookie(&uCopy, time.Now())
	}
	setCookie := func(raw string) error {
		if jar == nil {
			return nil
		}
		return jar.SetFromScript(&uCopy, raw, time.Now())
	}
	return localB, sessionB, getCookie, setCookie
}

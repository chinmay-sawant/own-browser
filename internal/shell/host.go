package shell

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/isolation"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/renderer"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/own-browser/internal/script"
	"github.com/chinmay-sawant/own-browser/internal/session"
	"github.com/chinmay-sawant/ownframe"
	"github.com/hajimehoshi/ebiten/v2"
	xhtml "golang.org/x/net/html"
)

// RunOptions matches own-code's desktop window and DevTools flags.
type RunOptions struct {
	DevTools             bool
	Perf                 bool
	DebugAddr            string
	MaxFPS               int
	WindowControl        bool
	SandboxFactory       isolation.CommandFactory
	DisableSandbox       bool
	DisableRemoteScripts bool
	DisableAudio         bool
}

// Run starts the desktop browser with default options.
func Run(ctx context.Context) error {
	return RunWithOptions(ctx, RunOptions{
		Perf:          true,
		WindowControl: true,
	})
}

// RunWithOptions opens the browser using ownframe.RunWithOptions so the window
// gets ownframe's built-in DevTools dock sidebar, text selection, idle pacing,
// and optional DebugAddr pprof server — matching own-code.
func RunWithOptions(ctx context.Context, opts RunOptions) error {
	if !opts.DisableSandbox && opts.SandboxFactory == nil {
		opts.SandboxFactory = renderer.CommandFactory()
	}
	h := newBrowserHost(ctx, opts)
	defer h.close()

	page, err := ownframe.NewWithOptions(ownframe.Config{
		Title:       "Own Browser",
		HTML:        h.composeHTML("", ""),
		StaticHTML:  true,
		Width:       1280,
		Height:      720,
		MinWidth:    480,
		MinHeight:   320,
		RetainState: true,
		DevTools:    opts.DevTools,
		Perf:        opts.Perf,
		Theme:       render.DefaultTheme,
	}, ownframe.WithPerf(opts.Perf))
	if err != nil {
		return err
	}
	h.page = page
	h.wake = ebiten.ScheduleFrame
	page.Window().SetDevTools(opts.DevTools)
	page.Window().SetPerf(opts.Perf)
	page.Form().SetFormValue("ob-address", homeURL)

	page.Handle(h.handlers())

	// Start loading the bundled start page immediately.
	h.submit(homeURL)

	winOpts := ownframe.WindowOptions{
		CustomHeader: opts.WindowControl,
		PlacementID:  "own-browser",
		MaxFPS:       opts.MaxFPS,
		Perf:         opts.Perf,
		DebugAddr:    opts.DebugAddr,
	}
	if opts.WindowControl {
		winOpts.Draggable = h.isDraggable
	}
	return ownframe.RunWithOptions(ctx, page, winOpts)
}

func (h *browserHost) handlers() ownframe.Handlers {
	return ownframe.Handlers{
		DragStart: h.beginVideoDrag, DragMove: h.moveVideoDrag, DragEnd: h.endVideoDrag,
		Click: h.onClick, Submit: h.onSubmit, OpenLink: h.onOpenLink,
		OpenLinkNewTab: h.onOpenLinkNewTab,
		KeyDown:        h.onKeyDown, KeyUp: h.onKeyUp, Change: h.onChange,
	}
}

type browserHost struct {
	dragVideo     *videoDrag
	bookmarksOpen bool // the "All bookmarks" list is showing
	videoActive   time.Time
	videoPointer  [2]int

	*Tab
	tabs             []*Tab
	activeIdx        int
	nextTabID        uint64
	profile          *session.Profile
	cache            *resource.HTTPCache
	allowOrigin      func(*url.URL) bool
	fixtureAssets    resource.AssetFetcher
	fixtureTransport http.RoundTripper
	wake             func()
	trust            script.TrustPolicy
	ctx              context.Context
	opts             RunOptions
	page             *ownframe.Page
	client           *resource.Client
	// initiator is the page whose link is being followed, if any.
	initiator *url.URL
	// post is the body of the form being submitted, if it uses POST.
	post *string
	// newTabKey reports that the key which sends a click to a new tab is down.
	newTabKey func() bool
	// offer is a question for the user, shown in the header until answered.
	offer *offer
	// downloadDir is where confirmed downloads go. saving counts those running.
	downloadDir   string
	saving        int
	saved         chan string
	results       chan result
	assets        chan resource.Completion
	assetDebounce time.Duration
	sandbox       *tabSandbox
	permissions   *policy.PermissionPolicy
}

func newBrowserHost(ctx context.Context, opts RunOptions) *browserHost {
	prof, _ := session.OpenProfile(session.ProfileConfig{ID: 1, Ephemeral: true})
	h := &browserHost{
		ctx:           ctx,
		newTabKey:     ctrlOrMetaDown,
		downloadDir:   defaultDownloadDir(),
		saved:         make(chan string, 8),
		opts:          opts,
		profile:       prof,
		cache:         resource.NewHTTPCache(nil),
		client:        resource.NewClient(),
		results:       make(chan result, 8),
		assets:        make(chan resource.Completion, 64),
		assetDebounce: 300 * time.Millisecond,
		permissions:   policy.NewPermissionPolicy(),
	}
	if prof != nil && prof.Cookies != nil {
		h.client.UseCookies(prof.Cookies)
	}
	if !opts.DisableSandbox && opts.SandboxFactory != nil {
		h.sandbox = newTabSandbox(opts.SandboxFactory, h.client.NewBrokerRouter(), defaultTabSandboxConfig())
	}
	first := h.allocTab(false)
	h.tabs = []*Tab{first}
	h.activeIdx = 0
	h.Tab = first
	return h
}

// CheckPermission evaluates a sensitive capability request for origin using the
// host's default-deny permission policy.
func (h *browserHost) CheckPermission(origin *url.URL, perm policy.Permission) policy.PermissionDecision {
	if h == nil || h.permissions == nil {
		return policy.PermissionDenied
	}
	return h.permissions.Check(origin, perm)
}

func (h *browserHost) close() {
	tabIDs := make([]uint64, 0, len(h.tabs))
	for _, t := range h.tabs {
		tabIDs = append(tabIDs, t.ID)
		t.close(h.page, h.profile)
	}
	h.tabs = nil
	if h.sandbox != nil {
		h.sandbox.closeAll(tabIDs)
	}
	if h.profile != nil {
		_ = h.profile.Close()
	}
}

func (h *browserHost) cancelAssets() {
	if h.Tab != nil {
		h.Tab.cancelAssets(h.page)
	}
}

func (h *browserHost) isDraggable(x, y int) bool {
	// Top strip of the custom header bar outside interactive controls.
	return y >= 0 && y < 4 && x >= 0
}

func (h *browserHost) submit(raw string) {
	target, err := navigation.Parse(strings.TrimSpace(raw))
	if err != nil {
		h.history.Stop()
		h.message = err.Error()
		h.syncChrome(h.ctx)
		return
	}
	h.open(target, demoURL(target), false)
}

func (h *browserHost) follow(href string) {
	current, ok := h.history.Current()
	if !ok {
		return
	}
	if u, err := url.Parse(href); err == nil && strings.EqualFold(u.Scheme, "mailto") {
		h.offerAddress(h.ctx, u)
		return
	}
	u, err := navigation.Resolve(current.Base, href)
	if err != nil {
		h.message = err.Error()
		h.syncChrome(h.ctx)
		return
	}
	h.initiator = current.URL
	h.open(u, current.Embedded && demoURL(u), false)
	h.initiator = nil
}

func (h *browserHost) open(u *url.URL, embedded, reload bool) {
	h.offer = nil
	h.bookmarksOpen = false
	tab := h.Tab
	if tab.playback != nil {
		tab.playback.request = 0
	}
	tab.blank = false
	tab.message = ""
	tab.addressText = u.String()
	if h.page != nil {
		h.page.Form().SetFormValue("ob-address", tab.addressText)
	}
	current, ok := tab.history.Current()
	samePage := ok && embedded == current.Embedded && navigation.SameDocument(u, current.URL)
	if h.post == nil && !reload && samePage && (u.Fragment != "" || current.URL.Fragment != "") {
		entry, _ := tab.history.Fragment(u, h.scrollY(), 0)
		if tab.live != nil {
			tab.live.runtime.SetLocation(h.ctx, u, entry.State, false)
		}
		tab.addressText = entry.URL.String()
		if h.page != nil {
			h.page.Form().SetFormValue("ob-address", tab.addressText)
			if u.Fragment != "" {
				if box, ok := h.page.BoxByID(u.Fragment); ok {
					h.page.ScrollTo(0, max(0, int(box.Y)-84))
				}
			}
		}
		return
	}
	h.load(tab, u, embedded, reload)
	h.syncChrome(h.ctx)
}

// load fetches u for tab. The result arrives on h.results.
func (h *browserHost) load(tab *Tab, u *url.URL, embedded, reload bool) uint64 {
	if h.sandbox != nil {
		if reload {
			_, _ = h.sandbox.retryTab(h.ctx, tab.ID, u, nil)
		} else {
			_, _ = h.sandbox.ensureTab(h.ctx, tab.ID, u, nil)
		}
	}
	ctx, id := tab.history.Begin(h.ctx, reload)

	ctx = resource.WithSite(ctx, h.initiator, true)
	if h.post != nil {
		ctx = resource.WithForm(ctx, *h.post, h.initiator)
	}
	h.initiator = nil
	h.scheduleFrame()
	client, results := h.client, h.results
	wake := h.wake
	tabID := tab.ID
	go func() {
		entry, disc, err := loadDocument(ctx, client, u, embedded)
		select {
		case results <- result{tabID: tabID, id: id, entry: entry, disc: disc, err: err, reload: reload}:
			if wake != nil {
				wake()
			}
		case <-ctx.Done():
		}
	}()
	return id
}

func (h *browserHost) onClick(ctx context.Context, box ownframe.Box) error {
	h.wantVideoTick()
	if box.Action == "bookmarks-all" {
		h.bookmarksOpen = !h.bookmarksOpen
		h.syncChrome(ctx)
		return nil
	}
	if h.bookmarksOpen {
		// Any other click dismisses the list, then does its own job.
		h.bookmarksOpen = false
		defer h.syncChrome(ctx)
	}
	if raw, ok := strings.CutPrefix(box.ID, "yt-quality-"); ok && h.live != nil && isYouTubeHost(h.live.base) {
		if slot := h.Tab.videos["ob-video-0"]; slot != nil && slot.player != nil {
			if height, err := strconv.Atoi(raw); err == nil {
				h.restartYouTube(slot, slot.snapshot().CurrentTime, height)
			}
		}
		return nil
	}
	if strings.HasPrefix(box.ID, "ob-video-track-") && box.W > 0 {
		x, _ := ebiten.CursorPosition()
		slot := h.Tab.videos["ob-video-"+strings.TrimPrefix(box.ID, "ob-video-track-")]
		if slot != nil && slot.player != nil {
			h.seekVideo(slot, max(0, min(1, (float64(x)-box.X)/box.W))*slot.snapshot().Duration)
		}
		return nil
	}
	if h.handleVideoClick(ctx, box.ID) {
		return nil
	}
	if p := h.live; p != nil && !p.runtime.Disposed() {
		if target := p.view.Target(box); target != nil {
			return h.activate(ctx, p, target)
		}
	}
	switch box.Action {
	case "nav-home":
		h.submit(homeURL)
	case "nav-back":
		h.move(ctx, -1)
	case "nav-forward":
		h.move(ctx, 1)
	case "nav-reload":
		if h.history.Pending() {
			h.history.Stop()
			h.message = ""
			h.syncChrome(ctx)
			return nil
		}
		if e, ok := h.history.Current(); ok {
			h.open(e.URL, e.Embedded, true)
		}
	case "nav-go":
		return h.submitAddress(ctx)
	case "nav-stop-js":
		h.StopScripts(ctx)
	case "nav-dev":
		h.page.Window().SetDevTools(!h.page.Window().DevTools())
		h.syncChrome(ctx)
	case "win-min":
		h.page.Window().Minimize()
	case "win-max":
		h.page.Window().ToggleMaximize()
		h.syncChrome(ctx)
	case "win-close":
		h.page.Window().Close()
	case "offer-yes":
		if o := h.offer; o != nil {
			h.offer = nil
			o.accept(ctx)
			h.syncChrome(ctx)
		}
	case "offer-no":
		h.offer = nil
		h.syncChrome(ctx)
	case "tab-new":
		h.OpenNewTab(ctx)
	default:
		if idStr, ok := strings.CutPrefix(box.Action, "tab-select:"); ok {
			if id, err := strconv.ParseUint(idStr, 10, 64); err == nil {
				h.SwitchToTab(ctx, id)
			}
		} else if idStr, ok := strings.CutPrefix(box.Action, "tab-close:"); ok {
			if id, err := strconv.ParseUint(idStr, 10, 64); err == nil {
				h.CloseTab(ctx, id)
			}
		} else if current, ok := h.history.Current(); ok && box.Action == "" {
			if form, field, ok := formAt(current.Forms, box.ID); ok && field.Type == "submit" && !field.Disabled {
				h.submitForm(ctx, form, field.ID)
			}
		} else if idxStr, ok := strings.CutPrefix(box.Action, "bookmark:"); ok {
			if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 0 && idx < len(bookmarks) {
				h.submit(bookmarks[idx].URL)
			}
		}
	}
	return nil
}

func (h *browserHost) onSubmit(ctx context.Context) error {
	if p := h.live; p != nil && h.page.Form().FocusID() != "ob-address" {
		n := p.view.ByID(h.page.Form().FocusID())
		if n != nil && n.Tag() == "input" && !p.runtime.Disposed() {
			if form := n.Form(); form != nil {
				return h.submitLive(ctx, p, form, form.DefaultSubmitter())
			}
		}
		return nil
	}
	if id := h.page.Form().FocusID(); id != "ob-address" {
		// Enter in a page field submits that field's form.
		if current, ok := h.history.Current(); ok {
			if form, field, ok := formAt(current.Forms, id); ok && field.Type != "textarea" {
				if field.Type != "submit" {
					id = defaultSubmitter(form)
				}
				h.submitForm(ctx, form, id)
			}
		}
		return nil
	}
	return h.submitAddress(ctx)
}

// submitAddress navigates and leaves the address bar, as other browsers do, so
// the next keys reach the page.
func (h *browserHost) submitAddress(ctx context.Context) error {
	target := h.page.Form().FormValue("ob-address")
	if err := h.page.Form().Focus(ctx, ""); err != nil {
		return err
	}
	h.submit(target)
	return nil
}

func ctrlOrMetaDown() bool {
	return ebiten.IsKeyPressed(ebiten.KeyControl) || ebiten.IsKeyPressed(ebiten.KeyMeta)
}

func (h *browserHost) onOpenLink(ctx context.Context, target *url.URL) error {
	if target == nil {
		return nil
	}
	current, ok := h.history.Current()
	switch {
	case ok && h.newTabKey():
		h.openInNewTab(ctx, target, true)
	case ok && current.NewTabLinks[target.String()]:
		h.openInNewTab(ctx, target, false)
	default:
		h.follow(target.String())
	}
	return nil
}

// onOpenLinkNewTab takes a middle click on a link.
func (h *browserHost) onOpenLinkNewTab(ctx context.Context, target *url.URL) error {
	if target != nil {
		h.openInNewTab(ctx, target, true)
	}
	return nil
}

// openInNewTab opens a web link in a new tab. A background tab loads while the
// current page stays up. Other schemes are followed as an ordinary click.
func (h *browserHost) openInNewTab(ctx context.Context, target *url.URL, background bool) {
	current, ok := h.history.Current()
	if !ok || (target.Scheme != "http" && target.Scheme != "https") {
		h.follow(target.String())
		return
	}
	embedded := current.Embedded && demoURL(target)
	h.initiator = current.URL
	if background {
		tab := h.allocTab(false)
		tab.addressText = target.String()
		tab.hidden = true
		h.tabs = append(h.tabs, tab)
		h.load(tab, target, embedded, false)
		h.syncChrome(ctx)
		return
	}
	h.OpenNewTab(ctx)
	_ = h.page.Form().Focus(ctx, "")
	h.initiator = current.URL
	h.open(target, embedded, false)
	h.initiator = nil
}

func normalizeShortcutKey(key string) string {
	k := strings.ToLower(key)
	var hasCtrl, hasAlt, hasShift bool
	base := k
	if k != "+" {
		parts := strings.Split(k, "+")
		base = parts[len(parts)-1]
		for _, p := range parts[:len(parts)-1] {
			switch p {
			case "ctrl", "meta":
				hasCtrl = true
			case "alt":
				hasAlt = true
			case "shift":
				hasShift = true
			}
		}
	}
	if ebiten.IsKeyPressed(ebiten.KeyControl) || ebiten.IsKeyPressed(ebiten.KeyMeta) {
		hasCtrl = true
	}
	if ebiten.IsKeyPressed(ebiten.KeyAlt) {
		hasAlt = true
	}
	if ebiten.IsKeyPressed(ebiten.KeyShift) {
		hasShift = true
	}
	var b strings.Builder
	if hasCtrl {
		b.WriteString("ctrl+")
	}
	if hasAlt {
		b.WriteString("alt+")
	}
	if hasShift {
		b.WriteString("shift+")
	}
	b.WriteString(base)
	return b.String()
}

func (h *browserHost) onKeyDown(ctx context.Context, key string) error {
	h.wantVideoTick()
	norm := normalizeShortcutKey(key)
	switch norm {
	case "ctrl+l", "alt+d", "f6":
		if h.page == nil {
			return nil
		}
		if err := h.page.Form().Focus(ctx, "ob-address"); err != nil {
			return err
		}
		return h.page.Edit().SelectAll(ctx)
	case "ctrl+t":
		h.OpenNewTab(ctx)
	case "ctrl+w":
		h.CloseActiveTab(ctx)
	case "ctrl+tab", "ctrl+pagedown":
		h.NextTab(ctx)
	case "ctrl+shift+tab", "ctrl+pageup":
		h.PrevTab(ctx)
	case "ctrl+1", "ctrl+2", "ctrl+3", "ctrl+4", "ctrl+5", "ctrl+6", "ctrl+7", "ctrl+8":
		idx := int(norm[len(norm)-1] - '1')
		if idx >= 0 && idx < len(h.tabs) {
			h.SwitchToTab(ctx, h.tabs[idx].ID)
		}
	case "ctrl+9":
		if len(h.tabs) > 0 {
			h.SwitchToTab(ctx, h.tabs[len(h.tabs)-1].ID)
		}
	case "alt+left", "alt+arrowleft":
		h.move(ctx, -1)
	case "alt+right", "alt+arrowright":
		h.move(ctx, 1)
	case "alt+home":
		h.submit(homeURL)
	case "ctrl+r", "f5":
		if e, ok := h.history.Current(); ok {
			h.open(e.URL, e.Embedded, true)
		}
	case "f12", "ctrl+shift+i":
		if h.page != nil {
			h.page.Window().SetDevTools(!h.page.Window().DevTools())
			h.syncChrome(ctx)
		}
	case "escape":
		if h.bookmarksOpen {
			h.bookmarksOpen = false
			h.syncChrome(ctx)
			return nil
		}
		dirty := false
		if h.history.Pending() {
			h.history.Stop()
			h.message = ""
			dirty = true
		}
		curURL := ""
		if cur, ok := h.history.Current(); ok && cur.URL != nil {
			curURL = cur.URL.String()
		}
		if h.page != nil && (h.page.Form().FocusID() == "ob-address" || h.addressText != curURL || h.page.Form().FormValue("ob-address") != curURL) {
			h.addressText = curURL
			h.page.Form().SetFormValue("ob-address", curURL)
			dirty = true
		}
		if dirty {
			h.syncChrome(ctx)
		}
	default:
		if h.videoShortcut(ctx, norm) {
			return nil
		}
		return h.key(ctx, "keydown", key)
	}
	return nil
}

func (h *browserHost) scrollY() int {
	if h.page == nil {
		return 0
	}
	_, y := h.page.Scroll().ScrollOffset()
	return y
}

func (h *browserHost) move(ctx context.Context, delta int) {
	entry, ok := h.history.Peek(delta)
	if !ok {
		return
	}
	cur, _ := h.history.Current()
	h.history.Move(delta, h.scrollY())
	if p := h.live; p != nil && cur.DocumentID != 0 && cur.DocumentID == entry.DocumentID && !p.runtime.Disposed() {
		p.base = entry.Base
		h.addressText = entry.URL.String()
		h.page.Form().SetFormValue("ob-address", h.addressText)
		p.chromeDirty = true
		if err := p.runtime.SetLocation(ctx, entry.URL, entry.State, true); err != nil {
			h.message = err.Error()
		}
		if err := h.flushLive(ctx, p); err != nil {
			h.message = err.Error()
		}
		h.page.ScrollTo(0, entry.Scroll)
		h.scheduleFrame()
		return
	}
	h.showEntry(ctx, entry, resource.Discovery{})
}

func (h *browserHost) onTick(ctx context.Context) error {
	for {
		select {
		case res := <-h.results:
			h.finish(ctx, res)
		case message := <-h.saved:
			h.saving--
			h.message = message
			h.syncChrome(ctx)
		default:
			goto drainAssets
		}
	}
drainAssets:
	h.drainAssets(ctx)
	h.tickLive(ctx)
	if h.sandbox != nil && h.Tab != nil {
		if state, _, _ := h.sandbox.tabState(h.Tab.ID); state == isolation.TabStateCrashed {
			const crashMsg = "Tab process crashed — reload to restart"
			if h.Tab.message != crashMsg {
				h.Tab.message = crashMsg
				h.syncChrome(ctx)
			}
		}
	}
	h.scheduleFrame()
	h.tickVideos(ctx)
	return nil
}

func (h *browserHost) finish(ctx context.Context, res result) {
	tab := h.Tab
	if res.tabID != 0 {
		tab, _ = h.tabByID(res.tabID)
		if tab == nil || tab.closed {
			return
		}
	}
	if tab == nil || !tab.history.Accepts(res.id) {
		return
	}
	// Keep the current document, frame, and sidebar while refreshing the stream metadata.
	if prefs := tab.playback; prefs != nil && prefs.request == res.id {
		prefs.request = 0
		current, ok := tab.history.Current()
		if tab == h.Tab && ok && res.err == nil && isYouTubeHost(res.entry.URL) && res.entry.URL.Scheme == current.URL.Scheme && res.entry.URL.Host == current.URL.Host && res.entry.URL.Query().Get("v") == current.URL.Query().Get("v") {
			old, ok1 := extractYouTubeJSON(current.RawHTML, "ytInitialPlayerResponse")
			fresh, ok2 := extractYouTubeJSON(res.entry.RawHTML, "ytInitialPlayerResponse")
			if ok1 && ok2 {
				tab.history.Stop()
				current.RawHTML = strings.Replace(current.RawHTML, old, fresh, 1)
				h.disposeLive()
				h.Tab.closeVideos(nil)
				if err := h.startLive(ctx, current); err != nil {
					h.message = err.Error()
				}
				h.scheduleFrame()
				return
			}
		}
	}
	var download *resource.Download
	if errors.As(res.err, &download) {
		h.offerDownload(ctx, tab, download)
		return
	}
	if res.err != nil {
		tab.history.Stop()
		tab.message = res.err.Error()
		if cur, ok := tab.history.Current(); ok {
			tab.addressText = cur.URL.String()
			if tab == h.Tab && h.page != nil {
				h.page.Form().SetFormValue("ob-address", tab.addressText)
			}
		}
		if tab == h.Tab {
			h.syncChrome(ctx)
		}
		return
	}
	prevScroll := tab.scrollY
	if tab == h.Tab {
		prevScroll = h.scrollY()
	}
	if tab.history.Commit(res.id, res.entry, prevScroll) {
		if h.sandbox != nil && res.entry.URL != nil {
			_, _ = h.sandbox.ensureTab(ctx, tab.ID, res.entry.URL, res.entry.CSP)
		}
		if tab == h.Tab {
			h.showEntry(ctx, res.entry, res.disc)
		} else {
			// Background tab finished loading: update its stored state without touching the active tab's surface.
			tab.disposeLive()
			tab.cancelAssets(nil)
			h.closeTabVideos(tab)
			tab.assetGen++
			tab.message = ""
			if res.entry.Status >= 400 {
				tab.message = fmt.Sprintf("HTTP %d", res.entry.Status)
			}
			tab.addressText = res.entry.URL.String()
			tab.bodyHTML, tab.pageCSS = splitHTMLBodyAndStyle(res.entry.HTML, res.entry.Base)
			tab.scrollY = res.entry.Scroll
			// Styles, images, and scripts start when the tab is first shown.
			tab.unshown = &res
			h.syncChrome(ctx)
		}
	}
}

func (h *browserHost) showEntry(ctx context.Context, entry navigation.Entry, disc resource.Discovery) {
	if h.sandbox != nil && h.Tab != nil && entry.URL != nil {
		_, _ = h.sandbox.ensureTab(ctx, h.Tab.ID, entry.URL, entry.CSP)
	}
	h.disposeLive()
	h.cancelAssets()
	h.dragVideo = nil
	h.closeTabVideos(h.Tab)
	h.startTabVideos(h.Tab, entry)
	h.assetGen++
	h.message = ""
	if entry.Status >= 400 {
		h.message = fmt.Sprintf("HTTP %d", entry.Status)
	}
	h.addressText = entry.URL.String()
	h.page.Form().SetFormValue("ob-address", h.addressText)

	if err := h.startLive(ctx, entry); err != nil {
		h.disposeLive()
		h.message = err.Error()
	}
	if h.live == nil {
		h.bodyHTML, h.pageCSS = splitHTMLBodyAndStyle(entry.HTML, entry.Base)
		h.renderComposed(ctx)
	}
	h.page.ScrollTo(0, entry.Scroll)
	h.startHostAssets(entry, disc)
	h.fireLoad(ctx)
	h.scheduleFrame()
}

func (h *browserHost) startHostAssets(entry navigation.Entry, disc resource.Discovery) {
	var fetcher resource.AssetFetcher = h.client
	if entry.Embedded {
		fetcher = h.fixtureAssets
	}
	if fetcher == nil || entry.URL == nil {
		return
	}
	if !entry.Embedded {
		fetcher = resource.PolicyFetcher(resource.SiteFetcher(fetcher, entry.URL), entry.URL, entry.CSP)
	}
	hasExternal := false
	for _, s := range disc.Stylesheets {
		if !s.Inline && s.URL != nil {
			hasExternal = true
			break
		}
	}
	if !hasExternal {
		for _, img := range disc.Images {
			if img.URL != nil {
				hasExternal = true
				break
			}
		}
	}
	if !hasExternal {
		return
	}
	ctx, cancel := context.WithCancel(h.ctx)
	h.assetCancel = cancel
	baseURL := entry.Base
	if baseURL == nil {
		baseURL = entry.URL
	}
	budget := resource.NewBudget(docBudgetBytes)
	d := &docAssets{
		ctx:          ctx,
		gen:          h.assetGen,
		policy:       entry.URL.Scheme + "://" + entry.URL.Host,
		csp:          entry.CSP,
		baseURL:      baseURL,
		baseHTML:     entry.BaseHTML,
		lastGoodHTML: entry.HTML,
		budget:       budget,
		scheduler: resource.NewScheduler(fetcher, resource.SchedulerConfig{
			Wake:             h.wake,
			StyleConcurrency: 4,
			MediaConcurrency: 4,
			Budget:           budget,
		}),
		slots:          resource.NewStylesheetSlots(disc.Stylesheets),
		out:            h.assets,
		styleSlots:     make(map[string][]int),
		images:         make(map[string]render.VerifiedImage),
		scheduledFonts: make(map[string]bool),
		fontURIs:       make(map[string]string),
		maskIcons:      make(map[string]string),
		classes:        documentClasses(entry.BaseHTML),
	}
	h.docAssets = d

	for i, spec := range disc.Stylesheets {
		if spec.Inline || spec.URL == nil {
			continue
		}
		d.scheduleStyle(i, spec.URL)
	}
	seenImg := make(map[string]bool, len(disc.Images))
	for _, img := range disc.Images {
		if img.URL == nil {
			continue
		}
		imgURL := d.upgradeURL(img.URL)
		keyURL := imgURL.String()
		if seenImg[keyURL] {
			continue
		}
		seenImg[keyURL] = true
		d.inFlight++
		d.scheduler.Fetch(d.ctx, d.gen, d.requestKey(keyURL, resource.KindImage), imgURL, render.DefaultImageLimits.MaxBytes, d.out)
	}

}

func (h *browserHost) drainAssets(ctx context.Context) {
	for {
		select {
		case comp := <-h.assets:
			if comp.Generation != h.assetGen || h.docAssets == nil || h.docAssets.gen != comp.Generation {
				continue
			}
			if h.docAssets.inFlight > 0 {
				h.docAssets.inFlight--
			}
			reload, redraw := h.docAssets.apply(h.page, comp)
			if reload {
				h.docAssets.pendingReload = true
			}
			if redraw {
				h.docAssets.pendingRedraw = true
			}
		default:
			goto flush
		}
	}
flush:
	d := h.docAssets
	if d == nil || (!d.pendingReload && !d.pendingRedraw) {
		return
	}
	now := time.Now()
	debounce := h.assetDebounce
	if h.page != nil && h.page.Probe().Display() == nil {
		// Fallback bitmap pages rasterize a full-document NRGBA canvas on every
		// Redraw; coalesce aggressively while assets are still arriving.
		debounce = max(debounce, 1500*time.Millisecond)
	}
	if debounce > 0 && d.inFlight > 0 {
		if d.lastFlush.IsZero() {
			d.lastFlush = now
			return
		}
		// Coalesce multiple stylesheet arrivals into a single full-DOM CSS
		// cascade while external stylesheets are still in flight.
		wait := debounce
		if d.pendingReload && len(d.styleSlots) > 0 {
			wait = max(wait, 1500*time.Millisecond)
		}
		if now.Sub(d.lastFlush) < wait {
			return
		}
	}
	needReload := d.pendingReload
	needRedraw := d.pendingRedraw
	d.pendingReload = false
	d.pendingRedraw = false
	d.lastFlush = now

	if needReload {
		d.assembledCSS = d.rewriteCSS(d.slots.Assemble())
		h.pageCSS = d.assembledCSS
		h.renderComposed(ctx)
	} else if needRedraw {
		if err := h.page.Redraw(ctx); err != nil {
			h.message = err.Error()
			h.renderComposed(ctx)
		}
	}
}

func (h *browserHost) syncChrome(ctx context.Context) {
	if h.page == nil {
		return
	}
	h.renderComposed(ctx)
}

func (h *browserHost) mergeExternalCSS(inlineCSS string) string {
	if h.docAssets == nil || h.docAssets.assembledCSS == "" {
		return inlineCSS
	}
	if inlineCSS == "" {
		return h.docAssets.assembledCSS
	}
	return h.docAssets.assembledCSS + "\n" + inlineCSS
}

func (h *browserHost) renderComposed(ctx context.Context) {
	if h.page == nil {
		return
	}
	if h.live != nil {
		var inlineCSS string
		h.bodyHTML, inlineCSS = splitHTMLBodyAndStyle(h.live.view.Source(), h.live.base)
		h.pageCSS = h.mergeExternalCSS(inlineCSS)
	}
	h.forgetVideoControls()
	full := h.composeHTML(h.bodyHTML, h.pageCSS)
	if len(full) > ownframe.MaxSourceSize {
		h.message = "page exceeds renderer source limit"
		full = h.composeHTML(h.bodyHTML, "")
	}
	render.RegisterDataImages(h.page, full)
	err := render.Replace(ctx, h.page, full)
	if err != nil || h.page.Probe().Display() == nil {
		// Either Load failed (e.g. software bitmap exceeded 64MP canvas limit)
		// or the page fell back to PathBitmap, which could later fail OwnFrame's
		// resize/DevTools Redraw if the page exceeds 64MP. Retry with strict
		// replay-safe overrides so the page stays on the vector display-list path.
		strict := h.composeHTML(h.bodyHTML, h.pageCSS+"\n"+strictReplayContentCSS)
		if len(strict) > ownframe.MaxSourceSize {
			strict = h.composeHTML(h.bodyHTML, strictReplayContentCSS)
		}
		if retryErr := render.Replace(ctx, h.page, strict); retryErr == nil {
			return
		} else if err == nil {
			err = retryErr
		}
		if err != nil {
			h.message = err.Error()
			plain := h.composeHTML(h.bodyHTML, strictReplayContentCSS)
			if len(plain) <= ownframe.MaxSourceSize {
				_ = render.Replace(ctx, h.page, plain)
			}
		}
	}
}

func (h *browserHost) composeHTML(bodyHTML, pageCSS string) string {
	view := ChromeView{
		LegacyCSS:     legacyCenterCSS,
		PageCSS:       strings.ReplaceAll(pageCSS, "</style", "<\\/style"),
		ChromeCSS:     browserChromeCSS,
		CanBack:       h.history.CanBack(),
		CanForward:    h.history.CanForward(),
		Loading:       h.history.Pending(),
		Address:       h.addressText,
		DevTools:      h.page != nil && h.page.Window().DevTools(),
		WindowControl: h.opts.WindowControl,
		Maximized:     h.page != nil && h.page.Window().Maximized(),
		Message:       h.message,
		MenuOpen:      h.bookmarksOpen,
		Body:          bodyHTML,
	}
	for _, tab := range h.tabs {
		view.AddTab(chromeTab{
			ID:         tab.ID,
			Active:     tab == h.Tab,
			Title:      sanitizeTabTitle(tab.Title(), 0),
			ShortTitle: sanitizeTabTitle(tab.Title(), maxTabTitleRunes),
		})
	}
	if cur, ok := h.history.Current(); ok {
		view.Offline = cur.Embedded
	}
	view.ScriptsRunning = h.live != nil && !h.live.runtime.Disposed()
	// A question takes the bookmarks' row until it is answered.
	if o := h.offer; o != nil {
		view.Asking, view.Question, view.Yes = true, o.text, o.yes
	}
	for i, bm := range bookmarks {
		view.AddBookmark(chromeBookmark{Index: i, URL: bm.URL, Label: bm.Label})
	}
	var b strings.Builder
	// The generated size estimate leaves out raw slots, so reserve those here.
	b.Grow(len(bodyHTML) + len(view.PageCSS) + len(browserChromeCSS) + 8192)
	view.RenderTo(&b)
	return b.String()
}

func splitHTMLBodyAndStyle(docHTML string, base *url.URL) (bodyHTML, cssText string) {
	if docHTML == "" {
		return "", ""
	}
	doc, err := xhtml.Parse(strings.NewReader(docHTML))
	if err != nil {
		return docHTML, ""
	}
	var css strings.Builder
	var bodyNode *xhtml.Node
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			switch n.Data {
			case "style":
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == xhtml.TextNode {
						css.WriteString(c.Data)
						css.WriteByte('\n')
					}
				}
				return
			case "body":
				bodyNode = n
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if bodyNode == nil {
		return docHTML, css.String()
	}
	// Resolve relative <a href="..."> and <img src="..."> against base so
	// ownframe's OpenLink receives every link click and image lookups match
	// the resolved absolute URLs registered by docAssets. Strip <script> tags
	// so raw script bodies never render as text, and replace any raw <video>
	// elements (from live JS DOM serialization) with the native player widget.
	videoIdx := 0
	var prepareBody func(*xhtml.Node)
	prepareBody = func(n *xhtml.Node) {
		// Keep the live player DOM intact for scripts. Only the native widget
		// belongs in the rendered copy of YouTube's player container.
		if n.Type == xhtml.ElementNode && (attrValue(n, "class") == "yt-player-host" || attrValue(n, "id") == "movie_player") && isYouTubeHost(base) {
			if attrValue(n, "class") == "yt-player-host" || n.FirstChild != nil {
				for n.FirstChild != nil {
					n.RemoveChild(n.FirstChild)
				}
				n.AppendChild(&xhtml.Node{Type: xhtml.ElementNode, Data: "video"})
				n.Attr = []xhtml.Attribute{{Key: "id", Val: "movie_player"}}
			}
		}
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if c.Type == xhtml.ElementNode && (c.Data == "script" || c.Data == "style") {
				n.RemoveChild(c)
				c = next
				continue
			}
			if c.Type == xhtml.ElementNode && c.Data == "video" {
				spec := navigation.VideoSpec{
					ID:       fmt.Sprintf("ob-video-%d", videoIdx),
					Index:    videoIdx,
					Controls: true,
				}
				for _, a := range c.Attr {
					switch a.Key {
					case "width":
						if v, err := strconv.Atoi(strings.TrimSpace(a.Val)); err == nil && v > 0 {
							spec.Width = v
						}
					case "height":
						if v, err := strconv.Atoi(strings.TrimSpace(a.Val)); err == nil && v > 0 {
							spec.Height = v
						}
					case "src":
						spec.SrcURL = strings.TrimSpace(a.Val)
					case "autoplay":
						spec.Autoplay = true
					case "loop":
						spec.Loop = true
					case "muted":
						spec.Muted = true
					}
				}
				if spec.SrcURL == "" {
					for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
						if ch.Type == xhtml.ElementNode && ch.Data == "source" {
							for _, a := range ch.Attr {
								if a.Key == "src" && strings.TrimSpace(a.Val) != "" {
									spec.SrcURL = strings.TrimSpace(a.Val)
									break
								}
							}
							if spec.SrcURL != "" {
								break
							}
						}
					}
				}
				videoIdx++
				widget := buildVideoWidget(spec)
				n.InsertBefore(widget, c)
				n.RemoveChild(c)
				c = next
				continue
			}
			if c.Type == xhtml.ElementNode && base != nil {
				switch c.Data {
				case "a":
					for i, a := range c.Attr {
						if a.Key == "href" {
							if resolved, err := navigation.Resolve(base, a.Val); err == nil {
								c.Attr[i].Val = resolved.String()
							}
							break
						}
					}
				case "img":
					var rawSrc, rawSrcset string
					srcIdx := -1
					for i, a := range c.Attr {
						switch a.Key {
						case "src":
							rawSrc = a.Val
							srcIdx = i
						case "srcset":
							rawSrcset = a.Val
						}
					}
					chosen := resource.ResolveImageSource(rawSrc, rawSrcset, resource.DefaultViewportWidth, resource.DefaultDPR)
					if trimmed := strings.TrimSpace(chosen); trimmed != "" {
						resolvedVal := trimmed
						if !strings.HasPrefix(strings.ToLower(trimmed), "data:") && !strings.HasPrefix(trimmed, "ob-video-") {
							if resolved, err := navigation.Resolve(base, trimmed); err == nil {
								resolvedVal = resolved.String()
							}
						}
						if srcIdx >= 0 {
							c.Attr[srcIdx].Val = resolvedVal
						} else {
							c.Attr = append(c.Attr, xhtml.Attribute{Key: "src", Val: resolvedVal})
						}
					}
				}
			}
			prepareBody(c)
			c = next
		}
	}
	prepareBody(bodyNode)
	if isYouTubeHost(base) {
		moveQualityIntoPlayer(bodyNode)
	}
	var out strings.Builder
	for c := bodyNode.FirstChild; c != nil; c = c.NextSibling {
		_ = xhtml.Render(&out, c)
	}
	return out.String(), css.String()
}

// moveQualityIntoPlayer puts the page's quality choices in the player's bar, so
// they sit with the other controls. Buttons keep their ids and classes.
func moveQualityIntoPlayer(root *xhtml.Node) {
	var quality, time *xhtml.Node
	var find func(*xhtml.Node)
	find = func(n *xhtml.Node) {
		switch attrValue(n, "class") {
		case "yt-quality":
			quality = n
		case "ob-video-time":
			if time == nil {
				time = n
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(root)
	if quality == nil || time == nil {
		return
	}
	quality.Parent.RemoveChild(quality)
	time.Parent.InsertBefore(quality, time.NextSibling)
}

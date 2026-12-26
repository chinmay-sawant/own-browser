package shell

import (
	"context"
	"errors"
	"fmt"
	"html"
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
	var b strings.Builder
	b.Grow(len(bodyHTML) + len(pageCSS) + 6144)
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><title>Own Browser</title>`)
	b.WriteString(`<style>` + legacyCenterCSS + `</style>`)
	if pageCSS != "" {
		b.WriteString(`<style>`)
		b.WriteString(strings.ReplaceAll(pageCSS, "</style", "<\\/style"))
		b.WriteString(`</style>`)
	}
	b.WriteString(`<style>`)
	b.WriteString(browserChromeCSS)
	b.WriteString(`</style></head><body><header id="ob-chrome">`)

	b.WriteString(`<div id="ob-tabs"><div id="ob-tab-list">`)
	for _, tab := range h.tabs {
		idStr := strconv.FormatUint(tab.ID, 10)
		fullTitle := sanitizeTabTitle(tab.Title(), 0)
		shortTitle := sanitizeTabTitle(tab.Title(), maxTabTitleRunes)
		tabClass := "ob-tab"
		if tab == h.Tab {
			tabClass += " ob-tab-active"
		}
		b.WriteString(`<div class="`)
		b.WriteString(tabClass)
		b.WriteString(`"><button id="ob-tab-`)
		b.WriteString(idStr)
		b.WriteString(`" class="ob-tab-select" data-action="tab-select:`)
		b.WriteString(idStr)
		b.WriteString(`" type="button" title="`)
		b.WriteString(html.EscapeString(fullTitle))
		b.WriteString(`"><span class="ob-tab-title">`)
		b.WriteString(html.EscapeString(shortTitle))
		b.WriteString(`</span></button><button id="ob-tab-close-`)
		b.WriteString(idStr)
		b.WriteString(`" class="ob-tab-close" data-action="tab-close:`)
		b.WriteString(idStr)
		b.WriteString(`" type="button" title="Close tab" aria-label="Close tab">&#215;</button></div>`)
	}
	b.WriteString(`</div><button id="ob-tab-new" class="ob-tab-new" data-action="tab-new" type="button" title="New tab (Ctrl+T)" aria-label="New tab">+</button></div>`)

	backClass := "ob-icon-btn"
	if !h.history.CanBack() {
		backClass += " ob-off"
	}
	fwdClass := "ob-icon-btn"
	if !h.history.CanForward() {
		fwdClass += " ob-off"
	}
	devClass := "ob-icon-btn"
	if h.page != nil && h.page.Window().DevTools() {
		devClass += " ob-active"
	}
	maximized := h.page != nil && h.page.Window().Maximized()

	b.WriteString(`<div id="ob-nav">`)
	b.WriteString(`<button id="ob-home" class="ob-icon-btn" data-action="nav-home" type="button" title="Home (Alt+Home)" aria-label="Home">` + svgHome + `</button>`)
	b.WriteString(`<button id="ob-back" class="` + backClass + `" data-action="nav-back" type="button" title="Back (Alt+Left)" aria-label="Back">` + svgBack + `</button>`)
	b.WriteString(`<button id="ob-forward" class="` + fwdClass + `" data-action="nav-forward" type="button" title="Forward (Alt+Right)" aria-label="Forward">` + svgForward + `</button>`)
	if h.history.Pending() {
		b.WriteString(`<button id="ob-reload" class="ob-icon-btn ob-stop" data-action="nav-reload" type="button" title="Stop (Esc)" aria-label="Stop">` + svgStop + `</button>`)
	} else {
		b.WriteString(`<button id="ob-reload" class="ob-icon-btn" data-action="nav-reload" type="button" title="Reload (Ctrl+R)" aria-label="Reload">` + svgReload + `</button>`)
	}

	b.WriteString(`<div id="ob-addr-wrap">`)
	if cur, ok := h.history.Current(); ok && cur.Embedded {
		b.WriteString(`<span class="ob-scheme" title="Offline demo">` + svgOffline + `</span>`)
	} else {
		b.WriteString(`<span class="ob-scheme" title="HTTPS">` + svgLock + `</span>`)
	}
	b.WriteString(`<input id="ob-address" type="text" value="`)
	b.WriteString(html.EscapeString(h.addressText))
	b.WriteString(`">`)
	b.WriteString(`<button id="ob-go" class="ob-go-btn" data-action="nav-go" type="button" title="Open address" aria-label="Go">` + svgGo + `</button>`)
	b.WriteString(`</div>`)

	if h.live != nil && !h.live.runtime.Disposed() {
		b.WriteString(`<button id="ob-stop-js" class="ob-stop-js-btn" data-action="nav-stop-js" type="button" title="Stop running scripts" aria-label="Stop JS">Stop JS</button>`)
	}

	b.WriteString(`<button id="ob-dev" class="` + devClass + `" data-action="nav-dev" type="button" title="Toggle DevTools (F12)" aria-label="DevTools">` + svgDevTools + `</button>`)

	if h.opts.WindowControl {
		b.WriteString(`<div id="ob-win-controls">`)
		b.WriteString(`<button id="ob-win-min" class="ob-win-btn" data-action="win-min" type="button" title="Minimize" aria-label="Minimize">` + svgWinMin + `</button>`)
		if maximized {
			b.WriteString(`<button id="ob-win-max" class="ob-win-btn" data-action="win-max" type="button" title="Restore" aria-label="Restore">` + svgWinRestore + `</button>`)
		} else {
			b.WriteString(`<button id="ob-win-max" class="ob-win-btn" data-action="win-max" type="button" title="Maximize" aria-label="Maximize">` + svgWinMax + `</button>`)
		}
		b.WriteString(`<button id="ob-win-close" class="ob-win-btn ob-win-close" data-action="win-close" type="button" title="Close" aria-label="Close">` + svgWinClose + `</button>`)
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div id="ob-bookmarks"><div id="ob-bm-list">`)
	shownBookmarks := bookmarks
	if o := h.offer; o != nil {
		// A question takes the bookmarks' row until it is answered.
		shownBookmarks = nil
		b.WriteString(`<span class="ob-ask">` + html.EscapeString(o.text) + `</span>`)
		b.WriteString(`<button id="ob-offer-yes" class="ob-bm" data-action="offer-yes" type="button">` + o.yes + `</button>`)
		b.WriteString(`<button id="ob-offer-no" class="ob-bm" data-action="offer-no" type="button">Cancel</button>`)
	}
	for i, bm := range shownBookmarks {
		idx := strconv.Itoa(i)
		b.WriteString(`<button id="ob-bm-`)
		b.WriteString(idx)
		b.WriteString(`" class="ob-bm" data-action="bookmark:`)
		b.WriteString(idx)
		b.WriteString(`" type="button" title="`)
		b.WriteString(html.EscapeString(bm.URL))
		b.WriteString(`">` + svgBookmark + `<span>`)
		b.WriteString(html.EscapeString(bm.Label))
		b.WriteString(`</span></button>`)
	}
	b.WriteString(`</div>`)
	if h.message != "" {
		b.WriteString(`<span class="ob-msg">`)
		b.WriteString(html.EscapeString(h.message))
		b.WriteString(`</span>`)
	} else if h.history.Pending() {
		b.WriteString(`<span class="ob-status">Loading&#8230;</span>`)
	}
	allClass := "ob-bm ob-bm-all"
	if h.bookmarksOpen {
		allClass += " ob-bm-open"
	}
	b.WriteString(`<button id="ob-bm-all" class="` + allClass + `" data-action="bookmarks-all" type="button" title="All bookmarks">` + svgBookmark + `<span>All bookmarks</span></button>`)
	b.WriteString(`</div></header>`)
	if h.bookmarksOpen {
		writeBookmarkMenu(&b)
	}
	b.WriteString(`<main id="ob-content">`)
	b.WriteString(bodyHTML)
	b.WriteString(`</main></body></html>`)
	return b.String()
}

// writeBookmarkMenu lists every bookmark, including those the bar has no room for.
func writeBookmarkMenu(b *strings.Builder) {
	b.WriteString(`<div id="ob-bm-menu">`)
	for i, bm := range bookmarks {
		idx := strconv.Itoa(i)
		b.WriteString(`<button id="ob-bmm-` + idx + `" class="ob-bm-item" data-action="bookmark:` + idx + `" type="button" title="`)
		b.WriteString(html.EscapeString(bm.URL))
		b.WriteString(`">` + svgBookmark + `<span>`)
		b.WriteString(html.EscapeString(bm.Label))
		b.WriteString(`</span></button>`)
	}
	b.WriteString(`</div>`)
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

const (
	svgHome       = `<svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M2.5 7.5 8 2.8l5.5 4.7"/><path d="M4.2 6.8V13h7.6V6.8"/></svg>`
	svgBack       = `<svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M10 3.2 5.2 8l4.8 4.8"/></svg>`
	svgForward    = `<svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M6 3.2 10.8 8 6 12.8"/></svg>`
	svgReload     = `<svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M13 8a5 5 0 1 1-1.4-3.5"/><path d="M13 2.8v2.7h-2.7"/></svg>`
	svgStop       = `<svg width="12" height="12" viewBox="0 0 12 12" fill="currentColor"><rect x="2" y="2" width="8" height="8" rx="1.5"/></svg>`
	svgLock       = `<svg width="12" height="12" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="3.5" y="7" width="9" height="6.5" rx="1.5"/><path d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2"/></svg>`
	svgOffline    = `<svg width="12" height="12" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3 4.5h10v7H3z"/><path d="M6 11.5v2h4v-2"/></svg>`
	svgGo         = `<svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M3 8h10"/><path d="M9 4l4 4-4 4"/></svg>`
	svgDevTools   = `<svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M5.5 4.5 2 8l3.5 3.5"/><path d="M10.5 4.5 14 8l-3.5 3.5"/><path d="M9.2 3.2 6.8 12.8"/></svg>`
	svgBookmark   = `<svg width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"><path d="M4 2.5h8v11L8 10.6 4 13.5z"/></svg>`
	svgWinMin     = `<svg width="11" height="11" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round"><path d="M2 6h8"/></svg>`
	svgWinMax     = `<svg width="11" height="11" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.1"><rect x="1.8" y="1.8" width="8.4" height="8.4" rx="0.5"/></svg>`
	svgWinRestore = `<svg width="11" height="11" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.1"><rect x="3.4" y="1.8" width="6.8" height="6.8" rx="0.5"/><path d="M1.8 3.6V10.2h6.6" stroke-width="1.3"/></svg>`
	svgWinClose   = `<svg width="11" height="11" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round"><path d="m2.5 2.5 7 7m0-7-7 7"/></svg>`
)

// legacyCenterCSS gives tables inside <center> the alignment old pages expect,
// applies the HTML5 [hidden] UA default, and sets baseline document reset
// rules before the page's styles so authors can override them.
const legacyCenterCSS = `center > table { margin-left: auto; margin-right: auto; text-align: left; }
[hidden], [hidden=""], .screen-reader-only, .sr-only { display: none !important; }
html, body { margin: 0; padding: 0; background: #ffffff; }`

const browserChromeCSS = `
html { scroll-padding-top: 82px !important; scrollbar-width: auto !important; scrollbar-color: #8ea3b2 #edf2f6 !important; }
#ob-chrome, #ob-chrome * { box-sizing: border-box !important; font-family: sans-serif !important; }
#ob-chrome {
  position: fixed !important; top: 0 !important; left: 0 !important; right: 0 !important; z-index: 999999 !important;
  height: 82px !important; overflow: hidden !important;
  background: #edf2f6 !important; border-bottom: 1px solid #c6d3dc !important;
  color: #1f3343 !important; padding: 3px 8px 3px 8px !important; margin: 0 !important;
}
#ob-tabs {
  display: flex !important; align-items: center !important; flex-wrap: nowrap !important;
  gap: 4px !important; overflow: hidden !important; height: 24px !important;
  margin: 0 0 3px 0 !important; padding: 0 !important;
}
#ob-tab-list {
  display: flex !important; align-items: center !important; flex-wrap: nowrap !important;
  flex: 0 1 auto !important; min-width: 0 !important; gap: 4px !important;
  overflow: hidden !important; height: 24px !important; margin: 0 !important; padding: 0 !important;
}
#ob-chrome .ob-tab {
  display: inline-flex !important; align-items: center !important; flex: 0 1 180px !important;
  min-width: 44px !important; max-width: 180px !important; height: 22px !important;
  padding: 0 2px 0 0 !important; margin: 0 !important; overflow: hidden !important;
  border: 1px solid transparent !important; border-radius: 8px !important;
  background: transparent !important; color: #365063 !important;
}
#ob-chrome .ob-tab:hover { background: #dce7ef !important; }
#ob-chrome .ob-tab.ob-tab-active {
  background: #ffffff !important; border-color: #c6d3dc !important; color: #1f3343 !important;
  font-weight: 600 !important;
}
#ob-chrome .ob-tab-select {
  flex: 1 1 auto !important; min-width: 0 !important; display: inline-flex !important;
  align-items: center !important; height: 20px !important; padding: 0 4px 0 7px !important;
  margin: 0 !important; border: none !important; background: transparent !important;
  color: inherit !important; font-size: 11px !important; line-height: 20px !important;
  text-align: left !important; cursor: pointer !important; overflow: hidden !important;
  white-space: nowrap !important; text-overflow: ellipsis !important;
}
#ob-chrome .ob-tab-title {
  display: block !important; min-width: 0 !important; overflow: hidden !important;
  white-space: nowrap !important; text-overflow: ellipsis !important;
}
#ob-chrome .ob-tab-close {
  flex: 0 0 auto !important; display: inline-flex !important; align-items: center !important;
  justify-content: center !important; width: 16px !important; height: 16px !important;
  padding: 0 !important; margin: 0 1px 0 0 !important; border: none !important;
  border-radius: 4px !important; background: transparent !important; color: #5a7081 !important;
  font-size: 12px !important; line-height: 16px !important; cursor: pointer !important;
}
#ob-chrome .ob-tab-close:hover { background: #cfe4f0 !important; color: #a73620 !important; }
#ob-chrome .ob-tab-new {
  flex: 0 0 auto !important; display: inline-flex !important; align-items: center !important;
  justify-content: center !important; width: 22px !important; height: 22px !important;
  padding: 0 !important; margin: 0 !important; border: none !important;
  border-radius: 11px !important; background: transparent !important; color: #155c73 !important;
  font-size: 14px !important; line-height: 20px !important; cursor: pointer !important;
}
#ob-chrome .ob-tab-new:hover { background: #dce7ef !important; }
#ob-nav {
  display: flex !important; align-items: center !important; flex-wrap: nowrap !important;
  gap: 5px !important; overflow: hidden !important;
  margin: 0 0 3px 0 !important; padding: 0 !important; height: 26px !important;
}
#ob-chrome .ob-icon-btn {
  flex: 0 0 auto !important;
  display: inline-flex !important; align-items: center !important; justify-content: center !important;
  width: 24px !important; height: 24px !important; padding: 0 !important; margin: 0 !important;
  border: 1px solid transparent !important; border-radius: 5px !important;
  background: transparent !important; color: #1f3343 !important; cursor: pointer !important;
}
#ob-chrome .ob-icon-btn:hover { background: #dce7ef !important; border-color: #c6d3dc !important; }
#ob-chrome .ob-icon-btn.ob-off { color: #9ab0bf !important; }
#ob-chrome .ob-icon-btn.ob-active { background: #155c73 !important; color: #ffffff !important; border-color: #155c73 !important; }
#ob-chrome .ob-icon-btn.ob-stop { color: #a73620 !important; }
#ob-chrome .ob-stop-js-btn {
  flex: 0 0 auto !important;
  display: inline-flex !important; align-items: center !important; justify-content: center !important;
  height: 24px !important; padding: 0 8px !important; margin: 0 !important;
  border: 1px solid #c6d3dc !important; border-radius: 12px !important;
  background: #ffffff !important; color: #a73620 !important;
  font-size: 11px !important; font-weight: 600 !important; line-height: 22px !important;
  cursor: pointer !important; white-space: nowrap !important;
}
#ob-chrome .ob-stop-js-btn:hover { background: #fbeae7 !important; border-color: #a73620 !important; }
#ob-addr-wrap {
  flex: 1 1 auto !important; min-width: 80px !important; overflow: hidden !important;
  display: flex !important; align-items: center !important;
  height: 24px !important; background: #ffffff !important;
  border: 1px solid #c6d3dc !important; border-radius: 12px !important;
  padding: 0 3px 0 8px !important; gap: 5px !important;
}
#ob-chrome .ob-scheme {
  flex: 0 0 auto !important;
  display: inline-flex !important; align-items: center !important; color: #155c73 !important;
}
#ob-address {
  flex: 1 1 auto !important; min-width: 0 !important; height: 20px !important; padding: 0 4px !important; margin: 0 !important;
  border: none !important; outline: none !important; background: transparent !important;
  color: #1f3343 !important; font-size: 12px !important; line-height: 20px !important;
}
#ob-chrome .ob-go-btn {
  flex: 0 0 auto !important;
  display: inline-flex !important; align-items: center !important; justify-content: center !important;
  width: 20px !important; height: 20px !important; padding: 0 !important; margin: 0 !important;
  border: none !important; border-radius: 10px !important;
  background: #155c73 !important; color: #ffffff !important; cursor: pointer !important;
}
#ob-win-controls {
  flex: 0 0 auto !important;
  display: inline-flex !important; align-items: center !important; gap: 2px !important;
  margin-left: 4px !important; padding-left: 4px !important; border-left: 1px solid #c6d3dc !important;
}
#ob-chrome .ob-win-btn {
  flex: 0 0 auto !important;
  display: inline-flex !important; align-items: center !important; justify-content: center !important;
  width: 26px !important; height: 22px !important; padding: 0 !important; margin: 0 !important;
  border: none !important; border-radius: 5px !important;
  background: transparent !important; color: #1f3343 !important; cursor: pointer !important;
}
#ob-chrome .ob-win-btn:hover { background: #dce7ef !important; }
#ob-chrome .ob-win-btn.ob-win-close:hover { background: #e81123 !important; color: #ffffff !important; }
#ob-bookmarks {
  display: flex !important; align-items: center !important; flex-wrap: nowrap !important;
  gap: 5px !important; overflow: hidden !important; height: 19px !important;
}
#ob-chrome .ob-bm {
  flex: 0 0 auto !important;
  display: inline-flex !important; align-items: center !important; justify-content: center !important;
  gap: 4px !important; height: 18px !important; padding: 0 7px !important; margin: 0 !important;
  border: 1px solid transparent !important; border-radius: 6px !important;
  background: transparent !important; color: #1f3343 !important; font-size: 10px !important;
  line-height: 18px !important; cursor: pointer !important; white-space: nowrap !important;
}
#ob-chrome .ob-bm:hover { background: #dce7ef !important; }
#ob-chrome #ob-offer-yes, #ob-chrome #ob-offer-no { background: #ffffff !important; border-color: #c6d3dc !important; }
#ob-bm-list {
  display: flex !important; align-items: center !important; flex-wrap: nowrap !important;
  flex: 1 1 auto !important; min-width: 0 !important; overflow: hidden !important;
  gap: 5px !important; height: 19px !important;
}
#ob-chrome .ob-bm-all.ob-bm-open { background: #dce7ef !important; }
#ob-bm-menu {
  position: fixed !important; top: 84px !important; right: 8px !important; width: 220px !important;
  z-index: 999999 !important; box-sizing: border-box !important; padding: 5px !important; margin: 0 !important;
  background: #ffffff !important; border: 1px solid #c6d3dc !important; border-radius: 8px !important;
}
#ob-bm-menu .ob-bm-item {
  display: flex !important; align-items: center !important; gap: 8px !important; width: 100% !important;
  height: 26px !important; padding: 0 8px !important; margin: 0 !important; box-sizing: border-box !important;
  border: none !important; border-radius: 5px !important; background: transparent !important;
  color: #1f3343 !important; font-family: sans-serif !important; font-size: 12px !important;
  text-align: left !important; white-space: nowrap !important; cursor: pointer !important;
}
#ob-bm-menu .ob-bm-item:hover { background: #cfe4f0 !important; color: #155c73 !important; }
#ob-chrome .ob-ask {
  flex: 0 1 auto !important; min-width: 0 !important; overflow: hidden !important; text-overflow: ellipsis !important;
  color: #1f3343 !important; font-size: 11px !important; white-space: nowrap !important;
}
#ob-chrome .ob-status {
  flex: 0 1 auto !important; min-width: 0 !important; overflow: hidden !important; text-overflow: ellipsis !important; color: #5a7081 !important; font-size: 10px !important; white-space: nowrap !important;
}
#ob-chrome .ob-msg {
  flex: 0 1 auto !important; min-width: 0 !important; overflow: hidden !important; text-overflow: ellipsis !important; color: #a73620 !important; font-size: 10px !important; white-space: nowrap !important;
}
#ob-content { padding-top: 82px; }
.ob-video-wrap {
  position: relative;
  display: flex;
  flex-direction: column;
  background: #0d1117;
  border: 1px solid #24303c;
  border-radius: 8px;
  overflow: hidden;
  width: 100%;
  max-width: 854px;
  margin: 8px 0;
}
.ob-video-frame {
  display: block;
  width: 100%;
  max-width: 854px;
  min-height: 220px;
  max-height: 440px;
  object-fit: contain;
  background: #000000;
  cursor: pointer;
}
.ob-video-overlay { position: absolute; left: 0; right: 0; bottom: 0; }
.ob-video-track {
 display: flex; justify-content: flex-start; align-items: center; width: 100%; height: 16px; background: rgba(120, 124, 134, 0.55); border: 0; padding: 0; cursor: pointer;
}
.ob-video-progress, .ob-video-buffer { display: block; height: 16px; width: 0; pointer-events: none; }
.ob-video-progress { background: #ff183c; }
.ob-video-buffer { background: #b8bbc3; }
.ob-video-thumb { display: block; flex: 0 0 14px; width: 14px; height: 14px; border-radius: 50%; background: #fff; pointer-events: none; }
.ob-video-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 9px 12px;
  background: rgba(13, 17, 23, 0.6);
  color: #e6edf3;
  font-family: sans-serif;
  font-size: 12px;
}
.ob-video-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 30px;
  padding: 0 12px;
  border: 1px solid rgba(255, 255, 255, 0.18);
  border-radius: 5px;
  background: rgba(33, 38, 45, 0.55);
  color: #e6edf3;
  font-size: 11px;
  font-weight: 600;
  line-height: 22px;
  cursor: pointer;
  white-space: nowrap;
}
.ob-video-btn:hover {
  background: #30363d;
  border-color: #58a6ff;
  color: #ffffff;
}
.ob-video-bar .yt-quality { margin: 0; gap: 4px; color: #e6edf3; font-size: 11px; }
.ob-video-bar .yt-quality button { padding: 4px 7px; font-size: 11px; color: #e6edf3; background: rgba(255, 255, 255, 0.12); }
.ob-video-bar .yt-quality button.selected { background: #ffffff; color: #111111; }
.ob-video-time {
  padding-right: 12px;
  margin-left: auto;
  color: #ffffff;
  font-size: 13px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
#ob-content, #ob-content *, #ob-content *::before, #ob-content *::after {
  background-attachment: scroll !important;
  mask: none !important;
  mask-image: none !important;
  -webkit-mask: none !important;
  -webkit-mask-image: none !important;
  mix-blend-mode: normal !important;
}
`

const strictReplayContentCSS = `
#ob-content, #ob-content *, #ob-content *::before, #ob-content *::after {
  background-attachment: scroll !important;
  mask: none !important;
  mask-image: none !important;
  -webkit-mask: none !important;
  -webkit-mask-image: none !important;
  filter: none !important;
  backdrop-filter: none !important;
  -webkit-backdrop-filter: none !important;
  mix-blend-mode: normal !important;
  clip-path: none !important;
  isolation: auto !important;
  transform: none !important;
}
`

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

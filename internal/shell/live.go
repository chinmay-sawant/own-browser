package shell

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/own-browser/internal/script"
	"github.com/chinmay-sawant/ownframe"
)

// livePage is owned by the desktop event loop, including VM entry and layout.
// Same-document traversal keeps the VM. Reload and document changes replace it.
type livePage struct {
	runtime             *script.Runtime
	scriptCancel        context.CancelFunc
	transport           http.RoundTripper
	chromeDirty         bool
	traversal           []int
	view                *render.LiveView
	base                *url.URL
	focus               *document.Node
	edited, loaded      bool
	width, height, x, y int
	activation          uint64
	lastPatch           render.PatchOutcome
	rebuilds            int
}

func (h *browserHost) disposeLive() {
	if h.Tab != nil {
		h.Tab.disposeLive()
	}
}

// StopScripts cancels and disposes the active tab's script runtime while
// keeping the current rendered page visible.
func (h *browserHost) StopScripts(ctx context.Context) bool {
	if h.live == nil || h.live.runtime.Disposed() {
		return false
	}
	if h.live.view != nil {
		body, css := splitHTMLBodyAndStyle(h.live.view.Source(), h.live.base)
		h.bodyHTML = body
		h.pageCSS = h.mergeExternalCSS(css)
	}
	h.disposeLive()
	h.message = "Scripts stopped"
	h.syncChrome(ctx)
	h.scheduleFrame()
	return true
}

func (h *browserHost) startLive(ctx context.Context, entry navigation.Entry) error {
	var source string
	if entry.Embedded {
		source = entry.Fixture.Source()
		if source == "" {
			return nil
		}
	} else {
		if h.opts.DisableRemoteScripts || entry.RawHTML == "" || h.sandbox == nil || h.Tab == nil {
			return nil
		}
		source = entry.RawHTML
	}

	var p *livePage
	if !entry.Embedded {
		sess, router, ok := h.sandbox.activeSession(h.Tab.ID)
		if !ok {
			return nil
		}
		if h.Tab.playback != nil && isYouTubeHost(entry.URL) && entry.URL.Path == "/watch" {
			prefs := h.Tab.playback
			source = strings.Replace(source, "/*ob-playback*/", fmt.Sprintf("window._obPrefs = {start:%d,quality:%d};", int(prefs.start), prefs.quality), 1)
		}
		doc, err := document.Parse(source)
		if err != nil {
			return err
		}
		scripts := script.ExtractScripts(doc)
		if len(scripts) == 0 {
			return nil
		}
		scriptCtx, scriptCancel := context.WithCancel(h.ctx)
		p = &livePage{
			scriptCancel: scriptCancel,
			base:         entry.Base,
			chromeDirty:  true,
		}
		p.view = render.NewLiveView(h.page, doc, func(source string) string {
			body, css := splitHTMLBodyAndStyle(source, p.base)
			if h.Tab != nil && len(h.Tab.videoOrder) == 0 {
				body = h.Tab.playback.loadingControls(body)
			}
			return h.composeHTML(body, h.mergeExternalCSS(css))
		})
		if _, err := p.view.Sync(ctx); err != nil {
			scriptCancel()
			return err
		}
		p.width, p.height = h.page.Size()
		p.x, p.y = h.page.Scroll().ScrollOffset()
		localB, sessionB, getCookie, setCookie := h.storageForTab(h.Tab, entry.URL)
		opts := script.Options{
			MediaSink: &tabMediaSink{host: h, tab: h.Tab},
			Page: script.PageOptions{
				URL:            entry.URL,
				State:          entry.State,
				Router:         router,
				Session:        sess,
				Wake:           h.wake,
				LocalStorage:   localB,
				SessionStorage: sessionB,
				GetCookie:      getCookie,
				SetCookie:      setCookie,
				AllowOrigin:    h.allowOrigin,
				ChangeState: func(target *url.URL, state string, replace bool) error {
					if h.live != p || !h.history.ChangeState(target, state, replace, h.scrollY()) {
						return resource.ErrDestination
					}
					p.base, p.chromeDirty = target, true
					h.addressText = target.String()
					h.page.Form().SetFormValue("ob-address", h.addressText)
					return nil
				},
				Traverse: func(delta int) {
					if delta != 0 {
						p.traversal = append(p.traversal, delta)
					}
				},
			},
			ScriptTimeout: 5 * time.Second,
			Viewport:      h.viewport,
			Layout: func(ctx context.Context, node *document.Node) (script.Layout, error) {
				if err := h.flushLive(ctx, p); err != nil {
					return script.Layout{}, err
				}
				box, ok := p.view.Box(node)
				if !ok && isYouTubeHost(p.base) {
					id, _ := node.GetAttribute("id")
					if id == "movie_player" || node.Tag() == "video" {
						box, ok = h.page.BoxByID("ob-video-img-0")
					}
				}
				if !ok {
					return script.Layout{}, nil
				}
				_, _, x, y := h.viewport()
				return script.Layout{X: box.X - x, Y: box.Y - y - contentTop, Width: box.W, Height: box.H, Style: p.view.Style(node)}, nil
			},
			OnDiagnostic: func(d script.Diagnostic) {
				p.chromeDirty = true
				if d.URL != "" && d.Line > 0 {
					h.message = fmt.Sprintf("%s:%d %s", d.URL, d.Line, d.Message)
				} else {
					h.message = d.Message
				}
			},
		}
		p.runtime, err = script.NewRemoteRuntime(doc, loop.New(h.assetGen, nil), nil, &h.trust, opts)
		if err != nil {
			scriptCancel()
			return err
		}
		h.live = p
		p.runtime.StartDocument(scriptCtx, scripts)
		return h.flushLive(ctx, p)
	}

	doc, err := document.Parse(source)
	if err != nil {
		return err
	}
	scripts := script.ExtractScripts(doc)
	if len(scripts) == 0 {
		return nil
	}
	scriptCtx, scriptCancel := context.WithCancel(h.ctx)
	p = &livePage{
		scriptCancel: scriptCancel,
		base:         entry.Base,
		transport:    h.fixtureTransport,
		chromeDirty:  true,
	}
	if p.transport == nil {
		p.transport = entry.Fixture
	}
	p.view = render.NewLiveView(h.page, doc, func(source string) string {
		body, css := splitHTMLBodyAndStyle(source, p.base)
		return h.composeHTML(body, h.mergeExternalCSS(css))
	})
	if _, err := p.view.Sync(ctx); err != nil {
		scriptCancel()
		return err
	}
	p.width, p.height = h.page.Size()
	p.x, p.y = h.page.Scroll().ScrollOffset()
	localB, sessionB, getCookie, setCookie := h.storageForTab(h.Tab, entry.URL)
	opts := script.Options{
		MediaSink: &tabMediaSink{host: h, tab: h.Tab},
		Page: script.PageOptions{
			URL: entry.URL, State: entry.State, Transport: p.transport, Wake: h.wake,
			LocalStorage:   localB,
			SessionStorage: sessionB,
			GetCookie:      getCookie,
			SetCookie:      setCookie,
			AllowOrigin:    h.allowOrigin,
			ChangeState: func(target *url.URL, state string, replace bool) error {
				if h.live != p || !h.history.ChangeState(target, state, replace, h.scrollY()) {
					return resource.ErrDestination
				}
				p.base, p.chromeDirty = target, true
				h.addressText = target.String()
				h.page.Form().SetFormValue("ob-address", h.addressText)
				return nil
			},
			Traverse: func(delta int) {
				if delta != 0 {
					p.traversal = append(p.traversal, delta)
				}
			},
		},
		Viewport: h.viewport,
		Layout: func(ctx context.Context, node *document.Node) (script.Layout, error) {
			if err := h.flushLive(ctx, p); err != nil {
				return script.Layout{}, err
			}
			box, ok := p.view.Box(node)
			if !ok {
				return script.Layout{}, nil
			}
			_, _, x, y := h.viewport()
			return script.Layout{X: box.X - x, Y: box.Y - y - contentTop, Width: box.W, Height: box.H, Style: p.view.Style(node)}, nil
		},
		OnDiagnostic: func(d script.Diagnostic) {
			p.chromeDirty = true
			h.message = fmt.Sprintf("%s:%d %s", d.URL, d.Line, d.Message)
		},
	}
	p.runtime, err = script.NewRuntime(entry.Fixture, doc, loop.New(h.assetGen, nil), nil, &h.trust, opts)
	if err != nil {
		scriptCancel()
		return err
	}
	h.live = p
	p.runtime.StartDocument(scriptCtx, scripts)
	return h.flushLive(ctx, p)
}

// The fixed header occupies the top of the same OwnFrame surface as the page.
const contentTop = 82

func (h *browserHost) viewport() (float64, float64, float64, float64) {
	w, height := h.page.Size()
	x, y := h.page.Scroll().ScrollOffset()
	return float64(w), float64(max(0, height-contentTop)), float64(x), float64(y)
}

func (h *browserHost) flushLive(ctx context.Context, p *livePage) error {
	if p != h.live || p.runtime.Disposed() || p.runtime.Loop().Generation() != h.assetGen {
		return nil
	}
	outcome, err := p.view.Sync(ctx)
	if err != nil {
		return err
	}
	if p.chromeDirty {
		p.chromeDirty = false
		if outcome != render.PatchRebuilt {
			h.syncChrome(ctx)
		}
	}
	if outcome != 0 {
		p.lastPatch = outcome
		if outcome == render.PatchRebuilt {
			p.rebuilds++
			if p.focus != nil {
				if box, ok := p.view.Box(p.focus); ok && box.ID != "" {
					if h.page.Form().FocusID() != box.ID {
						return h.page.Form().Focus(ctx, box.ID)
					}
				} else {
					p.focus = nil
					p.edited = false
					return h.page.Form().Focus(ctx, "")
				}
			}
		}
	}
	return nil
}

func (h *browserHost) fireLoad(ctx context.Context) {
	p := h.live
	if p == nil || p.loaded || !p.runtime.ScriptsDone() || p.runtime.Disposed() || (h.docAssets != nil && h.docAssets.inFlight > 0) {
		return
	}
	p.loaded = true
	_, err := p.runtime.DispatchWindow(ctx, &loop.Event{Type: "load"})
	if err == nil {
		err = h.flushLive(ctx, p)
	}
	if err != nil {
		h.message = err.Error()
	}
}

func (h *browserHost) tickLive(ctx context.Context) {
	p := h.live
	if p == nil || p.runtime.Disposed() {
		return
	}
	if len(p.traversal) > 0 {
		delta := p.traversal[0]
		p.traversal = p.traversal[1:]
		h.move(ctx, delta)
		if h.live != p {
			return
		}
	}
	p.syncFocus(ctx, h.page.Form().FocusID())
	w, height := h.page.Size()
	x, y := h.page.Scroll().ScrollOffset()
	if w != p.width || height != p.height {
		p.width, p.height = w, height
		p.runtime.DispatchWindow(ctx, &loop.Event{Type: "resize"})
	}
	if x != p.x || y != p.y {
		p.x, p.y = x, y
		p.runtime.DispatchEvent(ctx, p.runtime.Document().Root(), &loop.Event{Type: "scroll", Bubbles: true})
	}
	q := p.runtime.Loop()
	q.Tick()
	h.fireLoad(ctx)
	q.RunFrame()
	if err := h.flushLive(ctx, p); err != nil {
		h.message = err.Error()
	}
}

// OwnFrame consumes one deadline per frame. An asset poll must never postpone
// an earlier timer, and a pending animation must run on the next frame.
func (h *browserHost) scheduleFrame() {
	if h.page == nil {
		return
	}
	var at time.Time
	poll := h.history.Pending() || h.saving > 0
	if d := h.docAssets; d != nil && (d.inFlight > 0 || d.pendingReload || d.pendingRedraw) {
		poll = true
	}
	if p := h.live; p != nil && !p.runtime.Disposed() {
		q := p.runtime.Loop()
		poll = poll || p.runtime.Pending()
		if q.HasPendingFrames() || len(p.traversal) > 0 {
			at = time.Now()
		} else {
			at, _ = q.NextDeadline()
		}
		// These events can originate inside OwnFrame without a shell callback.
		poll = poll || p.runtime.Registry().Listens("resize", "scroll", "focus", "blur", "change")
	}
	// A permanently installed tick causes OwnFrame to poll every 125 ms.
	// Keep the handler only while there is work or a state change to detect.
	if need := poll || !at.IsZero(); need != h.page.Probe().Ticking() {
		if need {
			h.page.SetTick(h.onTick)
		} else {
			h.page.SetTick(nil)
		}
	}
	if !at.IsZero() {
		h.page.WantFrameAt(at)
	}
}

func (p *livePage) syncFocus(ctx context.Context, id string) {
	n := p.view.ByID(id)
	if n == p.focus {
		return
	}
	if p.focus != nil {
		if p.edited {
			p.runtime.DispatchEvent(ctx, p.focus, &loop.Event{Type: "change", Bubbles: true})
		}
		p.runtime.DispatchEvent(ctx, p.focus, &loop.Event{Type: "blur"})
	}
	p.edited = false
	p.focus = n
	if n != nil {
		p.runtime.DispatchEvent(ctx, n, &loop.Event{Type: "focus"})
	}
}

// OwnFrame maps both keyboard button activation and pointer release to Click.
// Dispatch only here, never a second time from keydown or Submit.
func (h *browserHost) activate(ctx context.Context, p *livePage, target *document.Node) error {
	p.activation++
	p.syncFocus(ctx, h.page.Form().FocusID())
	var anchor, button *document.Node
	for n := target; n != nil; n = n.Parent() {
		if n.SubmitButton() {
			button = n
			break
		}
		if n.Tag() == "a" && n.HasAttribute("href") {
			anchor = n
			break
		}
	}
	allow, err := p.runtime.DispatchClick(ctx, target)
	if err != nil {
		h.message = err.Error()
		return nil
	}
	if allow && button != nil && button.Connected() {
		if form := button.Form(); form != nil {
			return h.submitLive(ctx, p, form, button)
		}
	}
	if err = h.flushLive(ctx, p); err != nil {
		return err
	}
	h.scheduleFrame()
	if allow && anchor != nil && anchor.Connected() && h.live == p {
		if href, ok := anchor.GetAttribute("href"); ok {
			h.follow(href)
		}
	}
	return nil
}

func (h *browserHost) onKeyUp(ctx context.Context, key string) error {
	return h.key(ctx, "keyup", key)
}

func (h *browserHost) key(ctx context.Context, kind, key string) error {
	p := h.live
	if p == nil || p.runtime.Disposed() {
		return nil
	}
	p.syncFocus(ctx, h.page.Form().FocusID())
	if p.focus != nil {
		switch key {
		case "space":
			key = " "
		case "enter", "numpadenter":
			key = "Enter"
		}
		p.runtime.DispatchEvent(ctx, p.focus, &loop.Event{Type: kind, Key: key, Bubbles: true, Cancelable: true})
	}
	h.scheduleFrame()
	return h.flushLive(ctx, p)
}

func (h *browserHost) onChange(ctx context.Context, box ownframe.Box) error {
	p := h.live
	if p == nil || p.runtime.Disposed() {
		return nil
	}
	n := p.view.ByID(box.ID)
	if n == nil {
		return nil
	}
	p.syncFocus(ctx, h.page.Form().FocusID())
	typ, _ := n.GetAttribute("type")
	if typ == "checkbox" || typ == "radio" {
		n.SetFlag("checked", h.page.Form().FormChecked(box.ID))
	} else {
		n.SetValue(h.page.Form().FormValue(box.ID))
	}
	p.edited = true
	p.runtime.DispatchEvent(ctx, n, &loop.Event{Type: "input", Bubbles: true})
	h.scheduleFrame()
	return h.flushLive(ctx, p)
}

func (h *browserHost) submitLive(ctx context.Context, p *livePage, form, button *document.Node) error {
	event := &loop.Event{Type: "submit", Bubbles: true, Cancelable: true}
	if button != nil {
		if button.HasAttribute("disabled") {
			return nil
		}
		event.Submitter = loop.NodeID(button.Key().Serial)
	}
	allow, err := p.runtime.DispatchEvent(ctx, form, event)
	if err != nil {
		return err
	}
	h.scheduleFrame()
	if err := h.flushLive(ctx, p); err != nil {
		return err
	}
	if !allow || h.live != p || !form.Connected() {
		return nil
	}
	action, _ := form.GetAttribute("action")
	target, err := navigation.Resolve(p.base, action)
	if err != nil {
		h.message = "Form destination blocked"
		h.syncChrome(ctx)
		return nil
	}
	method, _ := form.GetAttribute("method")
	data := form.EncodeForm(button)
	if p.transport == nil {
		current, ok := h.history.Current()
		if ok && current.CSP != nil && !current.CSP.AllowFormAction(current.URL, target) {
			h.message = "Form submission blocked by Content-Security-Policy"
			h.syncChrome(ctx)
			return nil
		}
		if ok && current.URL != nil && current.URL.Scheme == "https" && target.Scheme != "https" {
			h.message = "blocked: this form would send your input without encryption"
			h.syncChrome(ctx)
			return nil
		}
		if ok {
			h.initiator = current.URL
		}
		if strings.EqualFold(method, "post") {
			h.post = &data
		} else {
			target.RawQuery = data
		}
		h.open(target, false, false)
		h.initiator, h.post = nil, nil
		return nil
	}
	if !resource.FixtureURL(target) {
		h.message = "Form destination blocked"
		h.syncChrome(ctx)
		return nil
	}
	if !strings.EqualFold(method, "post") {
		target.RawQuery = data
		h.open(target, true, false)
		return nil
	}
	// POST replies are data, never new capabilities to execute code.
	tabID := h.Tab.ID
	loadCtx, id := h.history.Begin(h.ctx, false)
	h.scheduleFrame()
	results, wake, transport := h.results, h.wake, p.transport
	go func() {
		resp, err := resource.FixtureRequest(loadCtx, transport, target, "POST", data, false)
		res := result{tabID: tabID, id: id, err: err}
		if err == nil {
			res.entry, res.disc, res.err = staticDocument(resp, true)
		}
		select {
		case results <- res:
			if wake != nil {
				wake()
			}
		case <-loadCtx.Done():
		}
	}()
	return nil
}

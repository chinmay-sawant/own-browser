package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	browser "github.com/chinmay-sawant/own-browser"
	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/own-browser/internal/script"
	"github.com/chinmay-sawant/ownframe"
)

func liveHost(t *testing.T) *browserHost {
	t.Helper()
	h := newBrowserHost(t.Context(), RunOptions{})
	t.Cleanup(h.close)
	page, err := render.NewSize(t.Context(), h.composeHTML("", ""), 960, 640)
	if err != nil {
		t.Fatal(err)
	}
	h.page = page
	page.Handle(h.handlers())
	return h
}

func visitDemo(t *testing.T, h *browserHost, path string) *livePage {
	t.Helper()
	h.submit("https://a.test/" + path)
	select {
	case res := <-h.results:
		h.finish(t.Context(), res)
	case <-time.After(5 * time.Second):
		t.Fatal("navigation timed out")
	}
	if h.live == nil || h.message != "" {
		t.Fatalf("no live page for %s: %s", path, h.message)
	}
	return h.live
}

func contentText(t *testing.T, h *browserHost) string {
	t.Helper()
	display := h.page.Probe().Display()
	if display == nil {
		t.Fatal("no display")
	}
	var b strings.Builder
	for _, op := range display.Ops {
		if op.Kind == ownframe.DisplayOpText && op.Y/display.PointsPerPixel >= contentTop {
			b.WriteString(op.Text)
		}
	}
	return b.String()
}

func liveFrame(t *testing.T, h *browserHost, name string) []byte {
	t.Helper()
	buf := h.page.Probe().PNGWithContext(t.Context())
	img, err := png.Decode(bytes.NewReader(buf))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(t.ArtifactDir(), name+".png"), buf, 0600); err != nil {
		t.Fatal(err)
	}
	// Compare only content. Toolbar captions and history controls differ.
	var pixels []byte
	for y := contentTop; y < img.Bounds().Max.Y; y++ {
		for x := 0; x < min(200, img.Bounds().Max.X); x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			pixels = append(pixels, byte(r>>8), byte(g>>8), byte(b>>8))
		}
	}
	return pixels
}

func TestHostInlinePixelsAndTrust(t *testing.T) {
	h := liveHost(t)
	ctx := t.Context()
	html, err := browser.Chapter("/d1")
	if err != nil {
		t.Fatal(err)
	}
	tr := newGatedTransport(map[string]mockResponse{
		"/d1":       {contentType: "text/html", body: []byte(html)},
		"/redirect": {status: 302, location: "https://a.test/d1"},
	})
	h.client = resource.NewClientWithTransport(tr)
	var waiting []byte
	for _, path := range []string{"d1", "redirect"} {
		u, _ := navigation.Parse("https://a.test/" + path)
		h.open(u, false, false)
		select {
		case res := <-h.results:
			if res.err != nil {
				t.Fatal(res.err)
			}
			h.finish(ctx, res)
		case <-time.After(5 * time.Second):
			t.Fatal("mock transport timed out")
		}
		if h.live != nil || h.trust.VMCreations() != 0 || contentText(t, h) != "Waiting" {
			t.Fatalf("scripted network document via %s", path)
		}
		pixels := liveFrame(t, h, path+"-network")
		if waiting != nil && !bytes.Equal(pixels, waiting) {
			t.Fatal("redirect changed content pixels")
		}
		waiting = pixels
		h.page.SetSize(640, 480)
		if err := h.page.Redraw(ctx); err != nil {
			t.Fatal(err)
		}
		if contentText(t, h) != "Waiting" {
			t.Fatal("network changed on resize")
		}
		h.page.SetSize(960, 640)
		t.Logf("network via %s final=%s gen=%d VMs=%d display=Waiting", path, h.addressText, h.assetGen, h.trust.VMCreations())
	}
	var before []byte
	h.page.Probe().SetAfterRedraw(func() {
		if before == nil && contentText(t, h) == "Waiting" && strings.HasSuffix(h.addressText, "/d1") {
			if cur, ok := h.history.Current(); ok && cur.Embedded {
				before = liveFrame(t, h, "d1-before")
			}
		}
	})
	p := visitDemo(t, h, "d1")
	h.page.Probe().SetAfterRedraw(nil)
	if !bytes.Equal(before, waiting) {
		t.Fatalf("initial embedded frame (%d bytes) differs from network", len(before))
	}
	doc := p.runtime.Document()
	if p.lastPatch != render.PatchApplied || h.trust.VMCreations() != 1 || doc.GetElementByID("state").TextContent() != "Ready" || contentText(t, h) != "Ready" {
		t.Fatalf("D1 outcome=%v display=%q", p.lastPatch, contentText(t, h))
	}
	ready := liveFrame(t, h, "d1-embedded")
	if bytes.Equal(ready, waiting) {
		t.Fatal("identical pixels before and after script")
	}
	h.syncChrome(ctx)
	if !bytes.Equal(ready, liveFrame(t, h, "d1-recomposed")) {
		t.Fatal("chrome refresh lost patch")
	}
	h.page.SetSize(640, 480)
	if err := h.page.Redraw(ctx); err != nil {
		t.Fatal(err)
	}
	if contentText(t, h) != "Ready" {
		t.Fatal("patch lost on resize")
	}
	t.Logf("embedded gen=%d revision=%d patch=%v rebuilds=%d scripts=%d VMs=%d display=Ready", h.assetGen, doc.Revision(), p.lastPatch, p.rebuilds, len(script.ExtractScripts(doc)), h.trust.VMCreations())
}

func liveBox(t *testing.T, p *livePage, n *document.Node) ownframe.Box {
	t.Helper()
	b, ok := p.view.Box(n)
	if !ok {
		t.Fatalf("missing live box for %v", n)
	}
	return b
}

func clickLive(t *testing.T, h *browserHost, box ownframe.Box) {
	t.Helper()
	if err := h.page.Click(t.Context(), box.X+box.W/2, box.Y+box.H/2); err != nil {
		t.Fatal(err)
	}
}

func TestHostD2(t *testing.T) {
	h := liveHost(t)
	ctx := t.Context()
	p := visitDemo(t, h, "d2")
	button := p.runtime.Document().GetElementByID("inc")
	for i, source := range []string{"pointer", "pointer", "pointer", "space", "enter"} {
		p.runtime.Console().Clear()
		if source == "pointer" {
			clickLive(t, h, liveBox(t, p, button))
		} else {
			if h.page.Form().FocusID() != "inc" {
				t.Fatal("lost button focus")
			}
			if err := h.page.Edit().KeyDown(ctx, source); err != nil {
				t.Fatal(err)
			}
			if source == "enter" {
				if err := h.page.Edit().Submit(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.page.Edit().KeyUp(ctx, source); err != nil {
				t.Fatal(err)
			}
		}
		if err := h.page.Testing().Tick(ctx); err != nil {
			t.Fatal(err)
		}
		got := p.runtime.Console().Entries()
		want := []string{fmt.Sprintf("click %d", i+1), "promise", "microtask", "timer"}
		if !slices.Equal(got, want) || contentText(t, h) != fmt.Sprintf("Increment%d", i+1) || p.activation != uint64(i+1) {
			t.Fatalf("%s log=%v display=%q activations=%d", source, got, contentText(t, h), p.activation)
		}
		t.Logf("gen=%d activation=%d source=%s target=%v trace=%v display=%q", h.assetGen, p.activation, source, button.Key(), got, contentText(t, h))
	}
	if err := h.page.Edit().KeyDown(ctx, "ctrl+l"); err != nil || h.page.Form().FocusID() != "ob-address" || !h.page.Form().FormSelected("ob-address") {
		t.Fatalf("address shortcut: %v", err)
	}
	old := p.runtime.Loop()
	called := false
	done := make(chan bool, 1)
	go func() { done <- old.Post(1, func() { called = true }) }()
	if !<-done {
		t.Fatal("current worker rejected")
	}
	if _, err := p.runtime.Eval(ctx, "stale.js", `button.innerHTML="<span>stale</span>"`); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := h.flushLive(cancelled, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("paint after cancellation: %v", err)
	}
	visitDemo(t, h, "d1")
	h.tickLive(ctx)
	if err := h.flushLive(ctx, p); err != nil || !old.Disposed() || old.DrainPosted() != 0 || called || contentText(t, h) != "Ready" {
		t.Fatalf("stale paint: %v %q", err, contentText(t, h))
	}
}

func TestHostMoveAndDefault(t *testing.T) {
	h := liveHost(t)
	p := visitDemo(t, h, "events")
	byID := p.runtime.Document().GetElementByID
	first := byID("same")
	old := liveBox(t, p, first)
	clickLive(t, h, old)
	click := func(id string) { t.Helper(); clickLive(t, h, liveBox(t, p, byID(id))) }
	click("move")
	clickLive(t, h, old)
	if byID("hits").TextContent() != "Clicks on first: 1" {
		t.Fatal("stale click")
	}
	clickLive(t, h, liveBox(t, p, first))
	if byID("hits").TextContent() != "Clicks on first: 2" {
		t.Fatal("listener lost on move")
	}
	click("remove")
	if _, ok := p.view.Box(first); ok {
		t.Fatal("detached hit")
	}
	click("restore")
	if byID("moved") != first || !strings.Contains(contentText(t, h), "<b>literal</b>") {
		t.Fatalf("reinsert: %q", contentText(t, h))
	}
	click("moved")
	if byID("hits").TextContent() != "Clicks on first: 3" {
		t.Fatal("lost listener on reinsert")
	}
	click("next")
	if h.history.Pending() || byID("status").TextContent() != "First navigation cancelled" {
		t.Fatal("preventDefault did not suppress link")
	}
	click("next")
	select {
	case res := <-h.results:
		if res.id != 2 || res.entry.URL.Path != "/book/next.html" {
			t.Fatalf("wrong default %+v", res)
		}
		h.finish(t.Context(), res)
	case <-time.After(5 * time.Second):
		t.Fatal("uncancelled link did not navigate")
	}
	if h.live != nil || !p.runtime.Disposed() {
		t.Fatal("old document still active")
	}
	p = visitDemo(t, h, "e")
	h.syncChrome(t.Context())
	if contentText(t, h) != "<b>literal</b>second" {
		t.Fatalf("exact E: %q", contentText(t, h))
	}
}

func TestHostInputAndLayout(t *testing.T) {
	h := liveHost(t)
	ctx := t.Context()
	p := visitDemo(t, h, "events")
	_, err := p.runtime.Eval(ctx, "input.js", `
	for(const name of ["focus","keydown","keyup","change","blur","input"]) {
		edit.addEventListener(name,e=>console.log(e.type,edit.value));
	}
	window.addEventListener("resize",()=>console.log("resize",innerWidth));
	document.addEventListener("scroll",()=>console.log("scroll",scrollY));
	`)
	if err != nil {
		t.Fatal(err)
	}
	n := p.runtime.Document().GetElementByID("edit")
	clickLive(t, h, liveBox(t, p, n))
	for _, err := range []error{h.page.Edit().KeyDown(ctx, "x"), h.page.Edit().Type(ctx, "x"), h.page.Edit().KeyUp(ctx, "x"), h.page.Edit().KeyDown(ctx, "ctrl+l"), h.onTick(ctx)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"DOMContentLoaded", "load", "focus ", "keydown ", "input x", "keyup x", "change x", "blur x"}
	if got := p.runtime.Console().Entries(); !slices.Equal(got, want) {
		t.Fatalf("input trace=%q", got)
	}
	h.page.SetSize(660, 340)
	if err := h.page.Redraw(ctx); err != nil {
		t.Fatal(err)
	}
	h.page.Scroll().SetScrollOffset(0, 90)
	h.tickLive(ctx)
	h.tickLive(ctx)
	want = append(want, "resize 660", "scroll 90")
	if got := p.runtime.Console().Entries(); !slices.Equal(got, want) {
		t.Fatalf("viewport trace=%q", got)
	}
	value, err := p.runtime.Eval(ctx, "measure.js", `edit.style.width="132px"; edit.getBoundingClientRect().top`)
	box := liveBox(t, p, n)
	if err != nil || value != fmt.Sprint(box.Y-contentTop-float64(h.scrollY())) {
		t.Fatalf("rect=%q %v box=%+v scroll=%d", value, err, box, h.scrollY())
	}
}

func TestHostDelayedLoad(t *testing.T) {
	for _, status := range []int{200, 404} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			h := liveHost(t)
			tr := newGatedTransport(map[string]mockResponse{"/image.png": {status: status, contentType: "image/png", body: makeSolidPNG(t, 4, 4, color.RGBA{G: 255, A: 255})}}, "/image.png")
			t.Cleanup(tr.releaseAll)
			h.fixtureAssets = resource.NewClientWithTransport(tr)
			wake := make(chan struct{}, 1)
			h.wake = func() { wake <- struct{}{} }
			u, _ := url.Parse("https://a.test/events")
			entry, _, err := loadDocument(t.Context(), nil, u, true)
			if err != nil {
				t.Fatal(err)
			}
			h.showEntry(t.Context(), entry, resource.DiscoverHTML(`<img src="/image.png">`, u))
			tr.waitStarted(t, "/image.png")
			log := h.live.runtime.Console()
			if got := log.Entries(); !slices.Equal(got, []string{"DOMContentLoaded"}) {
				t.Fatalf("early load: %v", got)
			}
			tr.release("/image.png")
			select {
			case <-wake:
			case <-time.After(5 * time.Second):
				t.Fatal("no resource wake")
			}
			h.onTick(t.Context())
			h.onTick(t.Context())
			if got := log.Entries(); !slices.Equal(got, []string{"DOMContentLoaded", "load"}) {
				t.Fatalf("late load: %v", got)
			}
		})
	}
}

func TestHostLiveRefusal(t *testing.T) {
	h := liveHost(t)
	ctx := t.Context()
	p := visitDemo(t, h, "d1")
	eval := func(src string) string {
		t.Helper()
		result, err := p.runtime.Eval(ctx, "reflow.js", src)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.flushLive(ctx, p); err != nil {
			t.Fatal(err)
		}
		return result
	}
	eval(`item.parentNode.innerHTML='<div id="d" style="width:200px"><span id="s" style="display:inline;font-family:sans-serif">abc</span></div>'`)
	before := p.rebuilds
	eval(`globalThis.runs=(globalThis.runs||0)+1;
	document.getElementById("s").textContent="a much longer text that resizes the span";`)
	if p.rebuilds != before+1 || p.lastPatch != render.PatchRebuilt {
		t.Fatalf("did not recover refusal: %v", p.lastPatch)
	}
	h.page.SetSize(600, 480)
	if err := h.page.Redraw(ctx); err != nil {
		t.Fatal(err)
	}
	if eval("runs") != "1" || !strings.Contains(strings.ReplaceAll(contentText(t, h), " ", ""), "amuchlongertextthatresizesthespan") {
		t.Fatalf("lost update: %q", contentText(t, h))
	}
	liveFrame(t, h, "refusal")
}

func TestHostDeadlines(t *testing.T) {
	h := liveHost(t)
	p := visitDemo(t, h, "d2")
	if h.page.Probe().Ticking() {
		t.Fatal("idle counter polls")
	}
	q := p.runtime.Loop()
	check := func() {
		t.Helper()
		h.scheduleFrame()
		want, _ := q.NextDeadline()
		if got := h.page.Testing().NextFrameAt(); !got.Equal(want) || !h.page.Probe().Ticking() {
			t.Fatalf("window deadline %v want %v", got, want)
		}
	}
	slow := q.SetTimeout(500*time.Millisecond, func() {})
	check()
	fast := q.SetTimeout(10*time.Millisecond, func() {})
	check()
	q.ClearTimeout(fast)
	q.ClearTimeout(slow)
	if _, err := p.runtime.Eval(t.Context(), "frame.js", `requestAnimationFrame(()=>{
		count.textContent="frame1";
		requestAnimationFrame(()=>count.textContent="frame2");
	});`); err != nil {
		t.Fatal(err)
	}
	h.scheduleFrame()
	for _, want := range []string{"Incrementframe1", "Incrementframe2"} {
		if at := h.page.Testing().NextFrameAt(); at.IsZero() || at.After(time.Now()) {
			t.Fatalf("no immediate frame: %v", at)
		}
		if err := h.page.Testing().Tick(t.Context()); err != nil || contentText(t, h) != want {
			t.Fatalf("frame: %v %q", err, contentText(t, h))
		}
	}
	if h.page.Probe().Ticking() {
		t.Fatal("still polling after second frame")
	}
}

func TestHostNestedHit(t *testing.T) {
	h := liveHost(t)
	p := visitDemo(t, h, "d1")
	ctx := t.Context()
	_, err := p.runtime.Eval(ctx, "nest.js", `
	item.innerHTML="<span>nested</span>";
	item.addEventListener("click",e=>console.log("capture",e.target===item.firstChild),true);
	item.firstChild.addEventListener("click",e=>console.log("target",e.currentTarget===item.firstChild));
	item.addEventListener("click",e=>console.log("bubble",e.currentTarget===item));
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.flushLive(ctx, p); err != nil {
		t.Fatal(err)
	}
	child := p.runtime.Document().GetElementByID("state").FirstChild()
	clickLive(t, h, liveBox(t, p, child))
	got := p.runtime.Console().Entries()
	if !slices.Equal(got, []string{"capture true", "target true", "bubble true"}) {
		t.Fatalf("path=%q", got)
	}
	t.Logf("nested target %v path=%q", child.Key(), got)
}

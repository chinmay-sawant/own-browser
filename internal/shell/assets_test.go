package shell

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

const (
	fixtureCReservedHTML = `<!doctype html>
<link rel="stylesheet" href="first.css">
<link rel="stylesheet" href="second.css">
<p id="label">Chapter list</p>
<img src="tile.png" width="32" height="32" alt="Green tile">
<img src="tile.png" width="32" height="32" alt="Second tile">
<p><a id="below" href="/notes/index.html">Notes</a></p>`

	fixtureCUnreservedHTML = `<!doctype html>
<link rel="stylesheet" href="first.css">
<link rel="stylesheet" href="second.css">
<p id="label">Chapter list</p>
<img src="tile.png" alt="Green tile">
<img src="tile.png" alt="Second tile">
<p><a id="below" href="/notes/index.html">Notes</a></p>`

	fixtureCFirstCSS  = `#label { color: #b42318; }`
	fixtureCSecondCSS = `#label { color: #175cd3; }`
	fixtureNotesHTML  = `<!doctype html><head><title>Notes</title></head><body><h1>Notes</h1></body>`
)

type mockResponse struct {
	status      int
	contentType string
	location    string
	body        []byte
}

type gatedTransport struct {
	mu       sync.Mutex
	routes   map[string]mockResponse
	gates    map[string]chan struct{}
	started  map[string]chan struct{}
	counts   map[string]int
	arrivals []string
}

func newGatedTransport(routes map[string]mockResponse, gatedPaths ...string) *gatedTransport {
	tr := &gatedTransport{
		routes:  routes,
		gates:   make(map[string]chan struct{}, len(gatedPaths)),
		started: make(map[string]chan struct{}, len(routes)),
		counts:  make(map[string]int),
	}
	for path := range routes {
		tr.started[path] = make(chan struct{})
	}
	for _, path := range gatedPaths {
		tr.gates[path] = make(chan struct{})
	}
	return tr
}

func (tr *gatedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	path := req.URL.Path
	tr.mu.Lock()
	tr.counts[req.URL.String()]++
	if ch, ok := tr.started[path]; ok {
		delete(tr.started, path)
		close(ch)
	}
	gate := tr.gates[path]
	route, ok := tr.routes[path]
	tr.mu.Unlock()

	if gate != nil {
		select {
		case <-gate:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}

	if !ok {
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("not found")),
			Request:    req,
		}, nil
	}

	tr.mu.Lock()
	tr.arrivals = append(tr.arrivals, req.URL.String())
	tr.mu.Unlock()

	h := make(http.Header)
	if route.contentType != "" {
		h.Set("Content-Type", route.contentType)
	}
	if route.location != "" {
		h.Set("Location", route.location)
	}
	status := route.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(bytes.NewReader(route.body)),
		Request:    req,
	}, nil
}

func (tr *gatedTransport) waitStarted(t *testing.T, path string) {
	t.Helper()
	tr.mu.Lock()
	ch, ok := tr.started[path]
	tr.mu.Unlock()
	if !ok {
		return
	}
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for request %s to start", path)
	}
}

func (tr *gatedTransport) release(path string) {
	tr.mu.Lock()
	ch, ok := tr.gates[path]
	if ok {
		delete(tr.gates, path)
	}
	tr.mu.Unlock()
	if ok {
		close(ch)
	}
}

func (tr *gatedTransport) releaseAll() {
	tr.mu.Lock()
	gates := tr.gates
	tr.gates = make(map[string]chan struct{})
	tr.mu.Unlock()
	for _, ch := range gates {
		close(ch)
	}
}

func (tr *gatedTransport) count(rawURL string) int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.counts[rawURL]
}

func (tr *gatedTransport) countSnapshot() map[string]int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	cp := make(map[string]int, len(tr.counts))
	for k, v := range tr.counts {
		cp[k] = v
	}
	return cp
}

func makeSolidPNG(t *testing.T, width, height int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode %dx%d PNG: %v", width, height, err)
	}
	return buf.Bytes()
}

func openRemote(t *testing.T, r *reader, rawURL string) {
	t.Helper()
	u, err := navigation.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	r.open(u, false, false)
	deliver(t, r)
}

func waitAsset(t *testing.T, r *reader) {
	t.Helper()
	select {
	case comp := <-r.assets:
		r.assets <- comp
		r.drainAssets()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for subresource completion")
	}
}

func linkRect(t *testing.T, r *reader, href string) image.Rectangle {
	t.Helper()
	for _, l := range r.links {
		if l.href == href {
			return r.bounds(l)
		}
	}
	t.Fatalf("link %q not found in %v", href, r.links)
	return image.Rectangle{}
}

func rectCenter(rect image.Rectangle) image.Point {
	return image.Pt(rect.Min.X+rect.Dx()/2, rect.Min.Y+rect.Dy()/2)
}

func displayTextColor(t *testing.T, page *ownframe.Page, needle string) color.RGBA {
	t.Helper()
	d := page.Probe().Display()
	if d == nil {
		t.Fatal("expected vector display")
	}
	for _, op := range d.Ops {
		if op.Kind == ownframe.DisplayOpText && strings.Contains(op.Text, needle) {
			alpha := op.Alpha
			if alpha == 0 {
				alpha = 1
			}
			return color.RGBA{
				R: uint8(math.Round(op.R * 255)),
				G: uint8(math.Round(op.G * 255)),
				B: uint8(math.Round(op.B * 255)),
				A: uint8(math.Round(alpha * 255)),
			}
		}
	}
	t.Fatalf("text containing %q not found in display ops", needle)
	return color.RGBA{}
}

func displayImageRects(t *testing.T, page *ownframe.Page) []image.Rectangle {
	t.Helper()
	d := page.Probe().Display()
	if d == nil {
		t.Fatal("expected vector display")
	}
	px := func(pt float64) int { return int(math.Round(pt / d.PointsPerPixel)) }
	var rects []image.Rectangle
	for _, op := range d.Ops {
		if data, _, _ := op.ImageBytes(); len(data) > 0 {
			rects = append(rects, image.Rect(px(op.X), px(op.Y), px(op.X+op.W), px(op.Y+op.H)))
		}
	}
	return rects
}

func decodePagePNG(t *testing.T, page *ownframe.Page) ([]byte, image.Image) {
	t.Helper()
	raw := page.Probe().PNG()
	if len(raw) == 0 {
		t.Fatal("page.Probe().PNG() returned empty bytes")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode page PNG: %v", err)
	}
	return raw, img
}

func sampleRGBA(img image.Image, pt image.Point) color.RGBA {
	return color.RGBAModel.Convert(img.At(pt.X, pt.Y)).(color.RGBA)
}

func formatCounts(counts map[string]int) string {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(string(rune('0' + counts[k])))
	}
	return b.String()
}

func TestFixtureCNormalAndReversed(t *testing.T) {
	wantBlue := color.RGBA{R: 0x17, G: 0x5c, B: 0xd3, A: 0xff}
	wantGreen := color.RGBA{R: 0x16, G: 0x80, B: 0x3c, A: 0xff}
	tilePNG := makeSolidPNG(t, 32, 32, wantGreen)

	runOrder := func(t *testing.T, name string, order []string) []byte {
		t.Helper()
		tr := newGatedTransport(map[string]mockResponse{
			"/assets/index.html": {status: 200, contentType: "text/html; charset=utf-8", body: []byte(fixtureCReservedHTML)},
			"/assets/first.css":  {status: 200, contentType: "text/css", body: []byte(fixtureCFirstCSS)},
			"/assets/second.css": {status: 200, contentType: "text/css", body: []byte(fixtureCSecondCSS)},
			"/assets/tile.png":   {status: 200, contentType: "image/png", body: tilePNG},
			"/notes/index.html":  {status: 200, contentType: "text/html; charset=utf-8", body: []byte(fixtureNotesHTML)},
		}, "/assets/first.css", "/assets/second.css", "/assets/tile.png")
		t.Cleanup(tr.releaseAll)

		r := newReader(t)
		r.client = resource.NewClientWithTransport(tr)
		openRemote(t, r, "https://a.test/assets/index.html")

		for _, p := range []string{"/assets/first.css", "/assets/second.css", "/assets/tile.png"} {
			tr.waitStarted(t, p)
		}

		linkBeforeImage := linkRect(t, r, "/notes/index.html")
		var linkAfterImage image.Rectangle
		arrivalIdx := make(map[string]int, len(order))

		for i, p := range order {
			arrivalIdx[p] = i
			tr.release(p)
			waitAsset(t, r)
			if p == "/assets/tile.png" {
				linkAfterImage = linkRect(t, r, "/notes/index.html")
			}
		}

		if got := tr.count("https://a.test/assets/tile.png"); got != 1 {
			t.Fatalf("%s: expected 1 coalesced request for tile.png, got %d", name, got)
		}
		if linkBeforeImage != linkAfterImage {
			t.Fatalf("%s: #below link rect shifted despite reserved dimensions: before=%v after=%v", name, linkBeforeImage, linkAfterImage)
		}

		gotLabel := displayTextColor(t, r.page, "Chapter list")
		if gotLabel != wantBlue {
			t.Fatalf("%s: #label color = #%02x%02x%02x, want #%02x%02x%02x",
				name, gotLabel.R, gotLabel.G, gotLabel.B, wantBlue.R, wantBlue.G, wantBlue.B)
		}

		rawPNG, img := decodePagePNG(t, r.page)
		imgRects := displayImageRects(t, r.page)
		if len(imgRects) != 2 {
			t.Fatalf("%s: expected 2 image rects, got %d (%v)", name, len(imgRects), imgRects)
		}
		var samples []color.RGBA
		for idx, rect := range imgRects {
			c := sampleRGBA(img, rectCenter(rect))
			samples = append(samples, c)
			if c != wantGreen {
				t.Fatalf("%s: tile[%d] at %v sampled #%02x%02x%02x, want #%02x%02x%02x",
					name, idx, rect, c.R, c.G, c.B, wantGreen.R, wantGreen.G, wantGreen.B)
			}
		}

		t.Logf("[%s] discovery=[0:/assets/first.css, 1:/assets/second.css] arrival=[first.css:%d, second.css:%d, tile.png:%d]",
			name, arrivalIdx["/assets/first.css"], arrivalIdx["/assets/second.css"], arrivalIdx["/assets/tile.png"])
		t.Logf("[%s] requests={%s}", name, formatCounts(tr.countSnapshot()))
		t.Logf("[%s] #label=#%02x%02x%02x linkBefore=%v linkAfter=%v tile0=%v(#%02x%02x%02x) tile1=%v(#%02x%02x%02x)",
			name, gotLabel.R, gotLabel.G, gotLabel.B, linkBeforeImage, linkAfterImage,
			imgRects[0], samples[0].R, samples[0].G, samples[0].B,
			imgRects[1], samples[1].R, samples[1].G, samples[1].B)

		return rawPNG
	}

	normalPNG := runOrder(t, "normal", []string{"/assets/first.css", "/assets/second.css", "/assets/tile.png"})
	reversedPNG := runOrder(t, "reversed", []string{"/assets/second.css", "/assets/tile.png", "/assets/first.css"})

	if !bytes.Equal(normalPNG, reversedPNG) {
		t.Fatal("normal and reversed Fixture C final PNGs are not byte-for-byte identical")
	}
	if err := os.WriteFile(filepath.Join(t.ArtifactDir(), "fixture-c-reserved.png"), reversedPNG, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFixtureCAbandoned(t *testing.T) {
	wantBlue := color.RGBA{R: 0x17, G: 0x5c, B: 0xd3, A: 0xff}
	wantGreen := color.RGBA{R: 0x16, G: 0x80, B: 0x3c, A: 0xff}
	tilePNG := makeSolidPNG(t, 32, 32, wantGreen)

	tr := newGatedTransport(map[string]mockResponse{
		"/assets/index.html": {status: 200, contentType: "text/html; charset=utf-8", body: []byte(fixtureCReservedHTML)},
		"/assets/first.css":  {status: 200, contentType: "text/css", body: []byte(fixtureCFirstCSS)},
		"/assets/second.css": {status: 200, contentType: "text/css", body: []byte(fixtureCSecondCSS)},
		"/assets/tile.png":   {status: 200, contentType: "image/png", body: tilePNG},
		"/notes/index.html":  {status: 200, contentType: "text/html; charset=utf-8", body: []byte(fixtureNotesHTML)},
	}, "/assets/first.css", "/assets/second.css", "/assets/tile.png")
	t.Cleanup(tr.releaseAll)

	r := newReader(t)
	r.client = resource.NewClientWithTransport(tr)
	openRemote(t, r, "https://a.test/assets/index.html")
	for _, p := range []string{"/assets/first.css", "/assets/second.css", "/assets/tile.png"} {
		tr.waitStarted(t, p)
	}
	oldGen := r.assetGen

	tr.release("/assets/second.css")
	waitAsset(t, r)
	if got := displayTextColor(t, r.page, "Chapter list"); got != wantBlue {
		t.Fatalf("expected blue label before navigation, got %+v", got)
	}

	clickLink(t, r, "/notes/index.html")
	deliver(t, r)

	beforePNG := r.page.Probe().PNG()
	beforeEntry, _ := r.history.Current()
	if beforeEntry.URL.Path != "/notes/index.html" || beforeEntry.Title != "Notes" || paintText(r) != "Notes" {
		t.Fatalf("unexpected Notes state: entry=%+v text=%q", beforeEntry, paintText(r))
	}

	// Release old page's remaining assets AND enqueue a synthetic stale completion
	// to verify stale generation completions are rejected even if already queued.
	tr.release("/assets/first.css")
	tr.release("/assets/tile.png")
	r.assets <- resource.Completion{
		Generation: oldGen,
		Key:        resource.RequestKey{URL: "https://a.test/assets/tile.png", Kind: resource.KindImage},
		Response:   resource.AssetResponse{Body: tilePNG},
	}
	r.drainAssets()

	afterPNG := r.page.Probe().PNG()
	afterEntry, _ := r.history.Current()
	if !bytes.Equal(beforePNG, afterPNG) {
		t.Fatal("late subresource from abandoned page altered Notes PNG")
	}
	if afterEntry.URL.Path != "/notes/index.html" || afterEntry.Title != "Notes" || paintText(r) != "Notes" {
		t.Fatalf("late subresource corrupted Notes entry: %+v text=%q", afterEntry, paintText(r))
	}
	t.Logf("[abandoned] oldGen=%d currentGen=%d notesURL=%s title=%q pngBytes=%d identical=true",
		oldGen, r.assetGen, afterEntry.URL.String(), afterEntry.Title, len(afterPNG))
}

func TestFixtureCTallImageClickShift(t *testing.T) {
	wantGreen := color.RGBA{R: 0x16, G: 0x80, B: 0x3c, A: 0xff}
	tallPNG := makeSolidPNG(t, 32, 200, wantGreen)

	tr := newGatedTransport(map[string]mockResponse{
		"/assets/index.html": {status: 200, contentType: "text/html; charset=utf-8", body: []byte(fixtureCUnreservedHTML)},
		"/assets/first.css":  {status: 200, contentType: "text/css", body: []byte(fixtureCFirstCSS)},
		"/assets/second.css": {status: 200, contentType: "text/css", body: []byte(fixtureCSecondCSS)},
		"/assets/tile.png":   {status: 200, contentType: "image/png", body: tallPNG},
		"/notes/index.html":  {status: 200, contentType: "text/html; charset=utf-8", body: []byte(fixtureNotesHTML)},
	}, "/assets/tile.png")
	t.Cleanup(tr.releaseAll)

	r := newReader(t)
	r.client = resource.NewClientWithTransport(tr)
	openRemote(t, r, "https://a.test/assets/index.html")
	tr.waitStarted(t, "/assets/tile.png")

	// Drain both ungated stylesheets before measuring linkBefore.
	for r.docAssets.slots.Pending() > 0 {
		waitAsset(t, r)
	}

	linkBefore := linkRect(t, r, "/notes/index.html")
	oldCenter := rectCenter(linkBefore)

	tr.release("/assets/tile.png")
	waitAsset(t, r)

	linkAfter := linkRect(t, r, "/notes/index.html")
	newCenter := rectCenter(linkAfter)
	if linkAfter.Min.Y <= linkBefore.Min.Y {
		t.Fatalf("expected #below link to move down after tall image arrival: before=%v after=%v", linkBefore, linkAfter)
	}
	if oldCenter.In(linkAfter) {
		t.Fatalf("old center %v still overlaps new link rect %v", oldCenter, linkAfter)
	}

	tallCapture := r.page.Probe().PNG()
	if err := os.WriteFile(filepath.Join(t.ArtifactDir(), "fixture-c-tall.png"), tallCapture, 0600); err != nil {
		t.Fatal(err)
	}

	// Clicking old center must do nothing.
	r.click(oldCenter.X, oldCenter.Y+barHeight)
	if r.history.Pending() {
		t.Fatalf("click at old center %v unexpectedly started navigation", oldCenter)
	}

	// Clicking new center must navigate to /notes/index.html.
	r.click(newCenter.X, newCenter.Y+barHeight)
	if !r.history.Pending() {
		t.Fatalf("click at new center %v did not start navigation", newCenter)
	}
	deliver(t, r)
	entry, _ := r.history.Current()
	if entry.URL.Path != "/notes/index.html" || paintText(r) != "Notes" {
		t.Fatalf("expected Notes after clicking shifted link, got %+v text=%q", entry, paintText(r))
	}
	t.Logf("[tall-shift] linkBefore=%v oldCenter=%v linkAfter=%v newCenter=%v navigated=%s",
		linkBefore, oldCenter, linkAfter, newCenter, entry.URL.String())
}

func TestFixtureCImportRedirectAndFont(t *testing.T) {
	wantRed := color.RGBA{R: 0xb4, G: 0x23, B: 0x18, A: 0xff}

	cases := []struct {
		name     string
		fontResp mockResponse
	}{
		{
			name:     "corrupt-font",
			fontResp: mockResponse{status: 200, contentType: "font/woff2", body: []byte("corrupt-font-bytes")},
		},
		{
			name:     "missing-font-404",
			fontResp: mockResponse{status: 404, contentType: "text/plain", body: []byte("not found")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := newGatedTransport(map[string]mockResponse{
				"/assets/index.html": {
					status:      200,
					contentType: "text/html; charset=utf-8",
					body:        []byte(`<!doctype html><link rel="stylesheet" href="first.css"><p id="label">Chapter list</p>`),
				},
				"/assets/first.css": {
					status:   302,
					location: "/theme/base.css",
				},
				"/theme/base.css": {
					status:      200,
					contentType: "text/css",
					body:        []byte(`@import "parts/type.css";`),
				},
				"/theme/parts/type.css": {
					status:      200,
					contentType: "text/css",
					body:        []byte(`@font-face { font-family: "TestFace"; src: url("../face.woff2"); } #label { color: #b42318; }`),
				},
				"/theme/face.woff2": tc.fontResp,
			})

			r := newReader(t)
			r.client = resource.NewClientWithTransport(tr)
			openRemote(t, r, "https://a.test/assets/index.html")

			// Wait until the font rejection is recorded (meaning base.css -> parts/type.css -> face.woff2 all completed).
			deadline := time.Now().Add(5 * time.Second)
			for !r.docAssets.fonts.Has("https://a.test/theme/face.woff2") {
				if time.Now().After(deadline) {
					t.Fatalf("timed out waiting for font rejection; counts=%v", tr.countSnapshot())
				}
				waitAsset(t, r)
			}

			for _, wantURL := range []string{
				"https://a.test/assets/first.css",
				"https://a.test/theme/base.css",
				"https://a.test/theme/parts/type.css",
				"https://a.test/theme/face.woff2",
			} {
				if got := tr.count(wantURL); got != 1 {
					t.Errorf("request count for %s = %d, want 1", wantURL, got)
				}
			}
			if got := displayTextColor(t, r.page, "Chapter list"); got != wantRed {
				t.Fatalf("#label color = #%02x%02x%02x, want #%02x%02x%02x", got.R, got.G, got.B, wantRed.R, wantRed.G, wantRed.B)
			}
			if !strings.Contains(paintText(r), "Chapter list") {
				t.Fatalf("page text lost on font error: %q", paintText(r))
			}
			if r.docAssets.fonts.Len() != 1 {
				t.Fatalf("expected 1 unique font rejection, got %d", r.docAssets.fonts.Len())
			}
			t.Logf("[%s] requests={%s} rejections=%v", tc.name, formatCounts(tr.countSnapshot()), r.docAssets.fonts.Rejections())
		})
	}
}

func TestAsyncLayoutNavigationAndAssets(t *testing.T) {
	pngBytes := makeSolidPNG(t, 32, 32, color.RGBA{0x16, 0x80, 0x3c, 255})
	tr := newGatedTransport(map[string]mockResponse{
		"/assets/index.html": {status: 200, contentType: "text/html; charset=utf-8", body: []byte(fixtureCReservedHTML)},
		"/assets/first.css":  {status: 200, contentType: "text/css", body: []byte(fixtureCFirstCSS)},
		"/assets/second.css": {status: 200, contentType: "text/css", body: []byte(fixtureCSecondCSS)},
		"/assets/tile.png":   {status: 200, contentType: "image/png", body: pngBytes},
	})

	r := newReader(t)
	r.asyncLayout = true
	r.layoutResults = make(chan assetLayoutResult, 4)
	r.client = resource.NewClientWithTransport(tr)

	openRemote(t, r, "https://a.test/assets/index.html")
	if r.page == nil || r.page.Probe().Display() == nil {
		t.Fatal("async navigation did not deliver a laid-out page")
	}

	wantBlue := color.RGBA{0x17, 0x5c, 0xd3, 255}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r.drainAssets()
		if r.docAssets != nil && r.docAssets.inFlight == 0 && !r.docAssets.layoutBusy && !r.docAssets.pendingReload && !r.docAssets.pendingRedraw {
			if got := displayTextColor(t, r.page, "Chapter list"); got == wantBlue {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("async asset layout did not settle to blue #label; got=%v lastErr=%q", displayTextColor(t, r.page, "Chapter list"), r.lastLayoutErr)
}

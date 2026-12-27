package compat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	browser "github.com/chinmay-sawant/own-browser"
	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/script"
	"github.com/chinmay-sawant/ownframe"
)

// RunOptions configures a single fixture page execution.
type RunOptions struct {
	Width         int
	Height        int
	ScriptTimeout time.Duration
	Clock         *loop.FakeClock
	Transport     http.RoundTripper
	URL           string
}

// PageSession holds the live DOM, render view, script runtime, and captured
// diagnostics for a single executed fixture page.
type PageSession struct {
	Doc         *document.Document
	Page        *ownframe.Page
	View        *render.LiveView
	Loop        *loop.Loop
	Registry    *loop.ListenerRegistry
	Runtime     *script.Runtime
	Diagnostics []script.Diagnostic
	Width       int
	Height      int
	ScrollX     float64
	ScrollY     float64
}

// Close disposes the script runtime and releases resources.
func (s *PageSession) Close() {
	if s != nil && s.Runtime != nil {
		s.Runtime.Dispose()
	}
}

// Sync flushes pending DOM mutations into OwnFrame and updates layout boxes.
func (s *PageSession) Sync(ctx context.Context) error {
	_, err := s.View.Sync(ctx)
	return err
}

type fixtureTransport struct{}

func (fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.Host != "a.test" {
		return nil, errors.New("compat: network blocked outside fixture origin")
	}
	status, mime, body := http.StatusNotFound, "text/plain", "Not found"
	if req.URL.Path == "/api/items" {
		status, mime, body = http.StatusOK, "application/json", `["Read"]`
	}
	return &http.Response{
		Request:    req,
		StatusCode: status,
		Header:     http.Header{"Content-Type": {mime}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

// RunPageFixture parses htmlSource into the authoritative DOM, renders it
// through OwnFrame/Blinkless via render.LiveView, binds Ekuma via script.Runtime,
// runs inline classic scripts, and settles timers and pending fixture fetches.
func RunPageFixture(ctx context.Context, htmlSource string, opts RunOptions) (*PageSession, error) {
	if opts.Width <= 0 {
		opts.Width = 960
	}
	if opts.Height <= 0 {
		opts.Height = 640
	}
	if opts.ScriptTimeout <= 0 {
		opts.ScriptTimeout = 3 * time.Second
	}
	if opts.URL == "" {
		opts.URL = "https://a.test/todo/compat.html"
	}
	parsedURL, err := url.Parse(opts.URL)
	if err != nil {
		return nil, fmt.Errorf("parse fixture URL: %w", err)
	}

	doc, err := document.Parse(htmlSource)
	if err != nil {
		return nil, fmt.Errorf("parse html: %w", err)
	}

	page, err := render.NewSize(ctx, "<body></body>", opts.Width, opts.Height)
	if err != nil {
		return nil, fmt.Errorf("render init: %w", err)
	}
	view := render.NewLiveView(page, doc, nil)
	if _, err := view.Sync(ctx); err != nil {
		return nil, fmt.Errorf("initial sync: %w", err)
	}

	_, cap, err := browser.LoadChapter("/todo/")
	if err != nil {
		return nil, fmt.Errorf("acquire fixture capability: %w", err)
	}

	var clk loop.Clock
	if opts.Clock != nil {
		clk = opts.Clock
	}
	evLoop := loop.New(1, clk)
	reg := loop.NewListenerRegistry()

	transport := opts.Transport
	if transport == nil {
		transport = fixtureTransport{}
	}

	sess := &PageSession{
		Doc:      doc,
		Page:     page,
		View:     view,
		Loop:     evLoop,
		Registry: reg,
		Width:    opts.Width,
		Height:   opts.Height,
	}

	var diagMu sync.Mutex
	rt, err := script.NewRuntime(cap, doc, evLoop, reg, script.NewTrustPolicy(), script.Options{
		ScriptTimeout: opts.ScriptTimeout,
		Page: script.PageOptions{
			URL:       parsedURL,
			Transport: transport,
		},
		OnDiagnostic: func(d script.Diagnostic) {
			diagMu.Lock()
			sess.Diagnostics = append(sess.Diagnostics, d)
			diagMu.Unlock()
		},
		Viewport: func() (float64, float64, float64, float64) {
			return float64(sess.Width), float64(sess.Height), sess.ScrollX, sess.ScrollY
		},
		Layout: func(lctx context.Context, n *document.Node) (script.Layout, error) {
			if _, err := view.Sync(lctx); err != nil {
				return script.Layout{}, err
			}
			box, ok := view.Box(n)
			if !ok {
				return script.Layout{}, errors.New("node has no layout box")
			}
			return script.Layout{
				X:      box.X - sess.ScrollX,
				Y:      box.Y - sess.ScrollY,
				Width:  box.W,
				Height: box.H,
				Style:  view.Style(n),
			}, nil
		},
	})
	if err != nil {
		return nil, fmt.Errorf("new script runtime: %w", err)
	}
	sess.Runtime = rt

	scripts := script.ExtractScripts(doc)
	if len(scripts) > 0 {
		rt.RunClassicScripts(ctx, opts.URL, scripts)
	}

	// Settle any pending fixture fetches and scheduled timers deterministically.
	settleDeadline := time.Now().Add(2 * time.Second)
	for {
		evLoop.Tick()
		deadline, hasTimer := evLoop.NextDeadline()
		if opts.Clock != nil && hasTimer {
			if delta := deadline.Sub(opts.Clock.Now()); delta > 0 {
				opts.Clock.Advance(delta)
			} else {
				opts.Clock.Advance(time.Millisecond)
			}
			evLoop.Tick()
			continue
		}
		if rt.Pending() || hasTimer {
			if time.Now().After(settleDeadline) {
				break
			}
			select {
			case <-evLoop.Wake():
				evLoop.Tick()
			case <-time.After(10 * time.Millisecond):
				evLoop.Tick()
			case <-ctx.Done():
				return sess, ctx.Err()
			}
			continue
		}
		break
	}

	if _, err := view.Sync(ctx); err != nil {
		return sess, fmt.Errorf("post-script sync: %w", err)
	}
	return sess, nil
}

// HarnessConfig controls how RunManifest executes selected tests.
type HarnessConfig struct {
	Width            int
	Height           int
	Timeout          time.Duration
	InjectHarnessErr map[string]string
	SimulateDropIDs  map[string]bool
}

// RunManifest executes every selected test in m and returns observations plus
// raw execution log output.
func RunManifest(ctx context.Context, m *Manifest, cfg HarnessConfig) ([]Observation, string, error) {
	if err := ValidateManifest(m); err != nil {
		return nil, "", err
	}
	if cfg.Width <= 0 {
		cfg.Width = 960
	}
	if cfg.Height <= 0 {
		cfg.Height = 640
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Second
	}

	var raw strings.Builder
	obs := make([]Observation, 0, len(m.Selected))

	for _, spec := range m.Selected {
		if cfg.SimulateDropIDs[spec.ID] {
			fmt.Fprintf(&raw, "[child-crash] dropped result for %s\n", spec.ID)
			continue
		}
		if msg, ok := cfg.InjectHarnessErr[spec.ID]; ok {
			o := Observation{
				ID:       spec.ID,
				Area:     spec.Area,
				Outcome:  OutcomeHarnessError,
				Artifact: spec.Fixture,
				Detail:   msg,
				Owner:    spec.Owner,
			}
			obs = append(obs, o)
			fmt.Fprintf(&raw, "[harness-error] %s: %s\n", spec.ID, msg)
			continue
		}

		start := time.Now()
		o := runSingleSpec(ctx, m, spec, cfg)
		o.DurationMs = time.Since(start).Milliseconds()
		obs = append(obs, o)
		fmt.Fprintf(&raw, "[%s] %s (%dms) %s\n", o.Outcome, o.ID, o.DurationMs, o.Detail)
	}

	return obs, raw.String(), nil
}

func runSingleSpec(ctx context.Context, m *Manifest, spec TestSpec, cfg HarnessConfig) (obs Observation) {
	obs = Observation{
		ID:       spec.ID,
		Area:     spec.Area,
		Artifact: spec.Fixture,
		Owner:    spec.Owner,
	}

	defer func() {
		if r := recover(); r != nil {
			obs.Outcome = OutcomeCrash
			obs.Detail = fmt.Sprintf("panic: %v", r)
		}
	}()

	fixturePath := filepath.Join(m.BaseDir, spec.Fixture)
	data, err := os.ReadFile(fixturePath)
	if err != nil {
		obs.Outcome = OutcomeHarnessError
		obs.Detail = fmt.Sprintf("read fixture: %v", err)
		return obs
	}
	if digest, err := m.FixtureDigest(spec.Fixture); err == nil {
		obs.FixtureDigest = digest
	}

	runCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	// Delegated click fixture requires pointer click simulation rather than auto-running.
	if spec.ID == "wpt/events/delegated-click" {
		res, err := RunDelegatedClick(runCtx, string(data), cfg.Width, cfg.Height)
		if err != nil {
			obs.Outcome = classifyErr(runCtx, err)
			obs.Detail = err.Error()
			return obs
		}
		obs.Assertions = 2
		if res.SpanClickOutput == "label / app" && res.ButtonPaddingOutput == "save / app" {
			obs.Outcome = OutcomePass
			obs.Detail = fmt.Sprintf("span=%q button=%q", res.SpanClickOutput, res.ButtonPaddingOutput)
		} else {
			obs.Outcome = OutcomeFail
			obs.Detail = fmt.Sprintf("span=%q button=%q", res.SpanClickOutput, res.ButtonPaddingOutput)
		}
		return obs
	}

	clk := loop.NewFakeClock(time.Unix(1700000000, 0))
	sess, err := RunPageFixture(runCtx, string(data), RunOptions{
		Width:         cfg.Width,
		Height:        cfg.Height,
		ScriptTimeout: cfg.Timeout,
		Clock:         clk,
		URL:           "https://a.test/todo/" + filepath.Base(spec.Fixture),
	})
	if sess != nil {
		defer sess.Close()
	}
	if err != nil {
		obs.Outcome = classifyErr(runCtx, err)
		obs.Detail = err.Error()
		return obs
	}

	statusNode := sess.Doc.GetElementByID("status")
	if statusNode == nil {
		obs.Outcome = OutcomeHarnessError
		obs.Detail = "fixture missing #status output element"
		return obs
	}

	statusText := strings.TrimSpace(statusNode.TextContent())
	obs.Assertions = 1
	switch {
	case statusText == "PASS":
		obs.Outcome = OutcomePass
		obs.Detail = "PASS"
	case strings.HasPrefix(statusText, "UNSUPPORTED:"):
		obs.Outcome = OutcomeUnsupported
		obs.Detail = strings.TrimPrefix(statusText, "UNSUPPORTED:")
	case strings.HasPrefix(statusText, "SKIP:"):
		obs.Outcome = OutcomeSkipped
		obs.Detail = strings.TrimPrefix(statusText, "SKIP:")
	case strings.HasPrefix(statusText, "FAIL"):
		obs.Outcome = OutcomeFail
		obs.Detail = statusText
	default:
		if len(sess.Diagnostics) > 0 {
			obs.Outcome = OutcomeFail
			obs.Detail = sess.Diagnostics[0].Message
		} else {
			obs.Outcome = OutcomeFail
			obs.Detail = fmt.Sprintf("unexpected status %q", statusText)
		}
	}
	return obs
}

func classifyErr(ctx context.Context, err error) Outcome {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return OutcomeTimeout
	}
	return OutcomeHarnessError
}

// Rect represents an axis-aligned rectangle in CSS pixels.
type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// DelegatedClickResult captures hit boxes and event outputs for P10.15.
type DelegatedClickResult struct {
	Width               int        `json:"width"`
	Height              int        `json:"height"`
	AppBox              Rect       `json:"app_box"`
	ButtonBox           Rect       `json:"button_box"`
	SpanBox             Rect       `json:"span_box"`
	ResultBox           Rect       `json:"result_box"`
	SpanHitPoint        [2]float64 `json:"span_hit_point"`
	ButtonPadHitPoint   [2]float64 `json:"button_pad_hit_point"`
	SpanClickOutput     string     `json:"span_click_output"`
	ButtonPaddingOutput string     `json:"button_padding_output"`
}

// RunDelegatedClick renders the delegated click fixture at (width, height),
// records actual painted boxes, clicks the center of #label and then the
// padding region of #save outside #label, and returns the resulting outputs.
func RunDelegatedClick(ctx context.Context, htmlSource string, width, height int) (*DelegatedClickResult, error) {
	sess, err := RunPageFixture(ctx, htmlSource, RunOptions{
		Width:  width,
		Height: height,
		URL:    "https://a.test/todo/delegated-click.html",
	})
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	appNode := sess.Doc.GetElementByID("app")
	saveNode := sess.Doc.GetElementByID("save")
	labelNode := sess.Doc.GetElementByID("label")
	resultNode := sess.Doc.GetElementByID("result")
	if appNode == nil || saveNode == nil || labelNode == nil || resultNode == nil {
		return nil, errors.New("delegated click fixture missing required elements")
	}

	appBox, ok1 := sess.View.Box(appNode)
	saveBox, ok2 := sess.View.Box(saveNode)
	labelBox, ok3 := sess.View.Box(labelNode)
	resBox, ok4 := sess.View.Box(resultNode)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return nil, fmt.Errorf("missing layout boxes: app=%v save=%v label=%v result=%v", ok1, ok2, ok3, ok4)
	}

	res := &DelegatedClickResult{
		Width:     width,
		Height:    height,
		AppBox:    Rect{X: appBox.X, Y: appBox.Y, W: appBox.W, H: appBox.H},
		ButtonBox: Rect{X: saveBox.X, Y: saveBox.Y, W: saveBox.W, H: saveBox.H},
		SpanBox:   Rect{X: labelBox.X, Y: labelBox.Y, W: labelBox.W, H: labelBox.H},
		ResultBox: Rect{X: resBox.X, Y: resBox.Y, W: resBox.W, H: resBox.H},
	}

	// 1. Click center of #label.
	spanX := labelBox.X + labelBox.W/2
	spanY := labelBox.Y + labelBox.H/2
	res.SpanHitPoint = [2]float64{spanX, spanY}
	target1 := hitTestNode(sess, spanX, spanY, labelNode)
	if _, err := sess.Runtime.DispatchClick(ctx, target1); err != nil {
		return nil, fmt.Errorf("dispatch span click: %w", err)
	}
	if err := sess.Sync(ctx); err != nil {
		return nil, fmt.Errorf("sync after span click: %w", err)
	}
	res.SpanClickOutput = strings.TrimSpace(resultNode.TextContent())

	// 2. Click inside #save padding outside #label.
	padX := saveBox.X + 4
	padY := saveBox.Y + 4
	if padX >= labelBox.X && padX <= labelBox.X+labelBox.W && padY >= labelBox.Y && padY <= labelBox.Y+labelBox.H {
		padX = saveBox.X + saveBox.W - 4
		padY = saveBox.Y + saveBox.H - 4
	}
	res.ButtonPadHitPoint = [2]float64{padX, padY}
	target2 := hitTestNode(sess, padX, padY, saveNode)
	if _, err := sess.Runtime.DispatchClick(ctx, target2); err != nil {
		return nil, fmt.Errorf("dispatch button padding click: %w", err)
	}
	if err := sess.Sync(ctx); err != nil {
		return nil, fmt.Errorf("sync after button click: %w", err)
	}
	res.ButtonPaddingOutput = strings.TrimSpace(resultNode.TextContent())

	return res, nil
}

// hitTestNode finds the innermost rendered box covering (x, y) and resolves
// its authoritative DOM node via LiveView.Target.
func hitTestNode(sess *PageSession, x, y float64, fallback *document.Node) *document.Node {
	display := sess.Page.Probe().Display()
	var boxes []ownframe.Box
	if display != nil {
		boxes = display.Boxes
	} else {
		boxes = sess.Page.Boxes()
	}
	var best *document.Node
	bestArea := -1.0
	for _, b := range boxes {
		if x >= b.X && x <= b.X+b.W && y >= b.Y && y <= b.Y+b.H {
			n := sess.View.Target(b)
			if n == nil {
				continue
			}
			area := b.W * b.H
			if best == nil || area <= bestArea {
				best = n
				bestArea = area
			}
		}
	}
	if best != nil {
		return best
	}
	return fallback
}

// RunEkumaSuite runs pure ECMAScript language conformance checks directly on
// Ekuma, kept separate from browser DOM/layout/fetch compatibility (P10.04).
func RunEkumaSuite(ctx context.Context) EkumaConformance {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"let-const-block", `(() => { let a = 1; { let a = 2; } return a; })()`, "1"},
		{"arrow-destructure", `(([a, ...rest]) => a + rest.length)([10, 20, 30])`, "12"},
		{"map-set", `(() => { const m = new Map([["k", 7]]); const s = new Set([1,1,2]); return m.get("k") + s.size; })()`, "9"},
		{"promise-syntax", `typeof Promise.resolve(42).then`, "function"},
		{"proxy-trap", `new Proxy({x: 3}, { get(t, k) { return t[k] * 2; } }).x`, "6"},
		{"json-roundtrip", `JSON.parse(JSON.stringify({ok: true})).ok`, "true"},
	}

	res := EkumaConformance{
		Engine:  "ekuma",
		Version: "v0.6.1",
		Total:   len(cases),
	}
	for _, tc := range cases {
		got, err := script.EvaluateExpression(ctx, tc.name, tc.src)
		if err == nil && got == tc.want {
			res.Pass++
		} else {
			res.Fail++
		}
	}
	return res
}

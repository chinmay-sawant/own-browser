package bench

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	browser "github.com/chinmay-sawant/own-browser"
	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/own-browser/internal/script"
	"github.com/chinmay-sawant/own-browser/internal/session"
	"github.com/chinmay-sawant/ownframe"
)

const (
	ScenarioResourceLoad   = "resource-load"
	ScenarioClickToPresent = "click-to-present"
	ScenarioTabLifecycle   = "tab-lifecycle"

	defaultViewport        = "960x640"
	defaultGraphicsBackend = "headless-probe"
	defaultLatencyLabel    = "submission-latency"
)

// Config configures a Phase 11 benchmark run.
type Config struct {
	Scenario        string
	FixturePath     string
	CacheState      string
	Viewport        string
	Samples         int
	ResultsPath     string
	GraphicsBackend string
	ScaleFactor     float64
	IdleObserve     time.Duration
	// InjectFrameDrop, when > 0, simulates a dropped/missing frame on the
	// 1-indexed sample so tests can verify that incomplete runs fail (P11.01).
	InjectFrameDrop int
}

// Run executes the requested benchmark scenario and, if cfg.ResultsPath is
// non-empty, writes the JSON result to that file.
func Run(ctx context.Context, cfg Config) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Viewport == "" {
		cfg.Viewport = defaultViewport
	}
	w, h, err := parseViewport(cfg.Viewport)
	if err != nil {
		return Result{}, err
	}
	if cfg.GraphicsBackend == "" {
		cfg.GraphicsBackend = defaultGraphicsBackend
	}
	if cfg.ScaleFactor <= 0 {
		cfg.ScaleFactor = 1.0
	}

	var res Result
	switch cfg.Scenario {
	case ScenarioResourceLoad:
		res, err = runResourceLoad(ctx, cfg, w, h)
	case ScenarioClickToPresent:
		res, err = runClickToPresent(ctx, cfg, w, h)
	case ScenarioTabLifecycle:
		res, err = runTabLifecycle(ctx, cfg, w, h)
	default:
		return Result{}, fmt.Errorf("bench: unknown scenario %q (want %s, %s, or %s)",
			cfg.Scenario, ScenarioResourceLoad, ScenarioClickToPresent, ScenarioTabLifecycle)
	}
	if err != nil {
		return res, err
	}

	if cfg.ResultsPath != "" {
		if werr := WriteResult(cfg.ResultsPath, res); werr != nil {
			return res, werr
		}
	}
	return res, nil
}

// WriteResult serializes res as indented JSON to path, creating parent
// directories as needed.
func WriteResult(path string, res Result) error {
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal benchmark result: %w", err)
	}
	data = append(data, '\n')
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create results directory: %w", err)
		}
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write benchmark result: %w", err)
	}
	return nil
}

func baseResult(cfg Config, fixturePath string, fixtureBytes []byte, cacheState string, requested int) Result {
	sum := sha256.Sum256(fixtureBytes)
	return Result{
		Scenario:         cfg.Scenario,
		Revision:         vcsRevision(),
		GoVersion:        runtime.Version(),
		OS:               runtime.GOOS,
		Arch:             runtime.GOARCH,
		GraphicsBackend:  cfg.GraphicsBackend,
		ScaleFactor:      cfg.ScaleFactor,
		Viewport:         cfg.Viewport,
		CacheState:       cacheState,
		FixturePath:      fixturePath,
		FixtureSHA256:    hex.EncodeToString(sum[:]),
		RequestedSamples: requested,
		LatencyLabel:     defaultLatencyLabel,
	}
}

func vcsRevision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	var rev, dirty string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if rev == "" {
		return "unknown"
	}
	return rev + dirty
}

func parseViewport(spec string) (int, int, error) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(spec)), "x")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("bench: invalid viewport %q (want WxH)", spec)
	}
	w, err := strconv.Atoi(parts[0])
	if err != nil || w <= 0 {
		return 0, 0, fmt.Errorf("bench: invalid viewport width in %q", spec)
	}
	h, err := strconv.Atoi(parts[1])
	if err != nil || h <= 0 {
		return 0, 0, fmt.Errorf("bench: invalid viewport height in %q", spec)
	}
	return w, h, nil
}

func finalizeSamples(res *Result, durations []time.Duration) error {
	if res.FailedSamples > 0 {
		return fmt.Errorf("bench: %s failed with %d incomplete sample(s)", res.Scenario, res.FailedSamples)
	}
	med, err := Median(durations)
	if err != nil {
		return err
	}
	p95, err := P95(durations)
	if err != nil {
		return err
	}
	res.Samples = len(durations)
	res.MedianMs = durationMs(med)
	res.P95Ms = durationMs(p95)
	res.RawSamplesNs = make([]int64, len(durations))
	for i, d := range durations {
		res.RawSamplesNs[i] = d.Nanoseconds()
	}
	return nil
}

func durationMs(d time.Duration) float64 {
	return float64(d.Nanoseconds()) / 1e6
}

// --- Scenario 1: resource-load (P11.01, P11.02) ---

const bundledFixtureC = `<!doctype html>
<link rel="stylesheet" href="first.css">
<link rel="stylesheet" href="second.css">
<p id="label">Chapter list</p>
<img src="tile.png" width="32" height="32" alt="Green tile">
<img src="tile.png" width="32" height="32" alt="Second tile">
<p><a id="below" href="/notes/index.html">Notes</a></p>
`

const (
	fixtureCFirstCSS  = `#label { color: #b42318; }`
	fixtureCSecondCSS = `#label { color: #175cd3; }`
)

type fixtureAssetTransport struct {
	htmlPath    string
	htmlBody    []byte
	baseDir     string
	tilePNG     []byte
	requests    atomic.Int64
	bytesServed atomic.Int64
}

func newFixtureAssetTransport(htmlPath string, htmlBody []byte) (*fixtureAssetTransport, error) {
	pngBytes, err := makeGreenTilePNG()
	if err != nil {
		return nil, err
	}
	baseDir := ""
	if htmlPath != "" {
		baseDir = filepath.Dir(htmlPath)
	}
	return &fixtureAssetTransport{
		htmlPath: htmlPath,
		htmlBody: htmlBody,
		baseDir:  baseDir,
		tilePNG:  pngBytes,
	}, nil
}

func makeGreenTilePNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	green := color.RGBA{R: 0x16, G: 0x80, B: 0x3c, A: 0xff}
	for y := range 32 {
		for x := range 32 {
			img.SetRGBA(x, y, green)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (t *fixtureAssetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	t.requests.Add(1)

	var (
		body         []byte
		contentType  string
		cacheControl string
		etag         string
	)

	switch req.URL.Path {
	case "/assets/index.html":
		body = t.htmlBody
		contentType = "text/html; charset=utf-8"
		cacheControl = "no-cache"
		etag = `"doc-v1"`
	case "/assets/first.css":
		body = []byte(fixtureCFirstCSS)
		contentType = "text/css"
		cacheControl = "max-age=300"
		etag = `"first-css-v1"`
	case "/assets/second.css":
		body = []byte(fixtureCSecondCSS)
		contentType = "text/css"
		cacheControl = "max-age=300"
		etag = `"second-css-v1"`
	case "/assets/tile.png":
		body = t.tilePNG
		contentType = "image/png"
		cacheControl = "max-age=300"
		etag = `"tile-png-v1"`
	default:
		if t.baseDir != "" {
			rel := strings.TrimPrefix(req.URL.Path, "/assets/")
			if raw, err := os.ReadFile(filepath.Join(t.baseDir, filepath.FromSlash(rel))); err == nil {
				body = raw
				contentType = sniffContentType(rel)
				cacheControl = "max-age=300"
				sum := sha256.Sum256(raw)
				etag = `"` + hex.EncodeToString(sum[:8]) + `"`
			}
		}
		if body == nil {
			switch {
			case strings.HasSuffix(req.URL.Path, ".css"):
				body = []byte("body { margin: 0; }")
				contentType = "text/css"
				cacheControl = "max-age=300"
				etag = `"fallback-css"`
			case strings.HasSuffix(req.URL.Path, ".png"), strings.HasSuffix(req.URL.Path, ".jpg"), strings.HasSuffix(req.URL.Path, ".webp"):
				body = t.tilePNG
				contentType = "image/png"
				cacheControl = "max-age=300"
				etag = `"fallback-img"`
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Status:     "404 Not Found",
					Proto:      "HTTP/1.1",
					ProtoMajor: 1,
					ProtoMinor: 1,
					Header:     http.Header{"Content-Type": {"text/plain"}},
					Body:       io.NopCloser(strings.NewReader("not found")),
					Request:    req,
				}, nil
			}
		}
	}

	if inm := req.Header.Get("If-None-Match"); inm != "" && inm == etag {
		return &http.Response{
			StatusCode: http.StatusNotModified,
			Status:     "304 Not Modified",
			Proto:      "HTTP/1.1",
			ProtoMajor: 1,
			ProtoMinor: 1,
			Header: http.Header{
				"ETag":          {etag},
				"Cache-Control": {cacheControl},
			},
			Body:    io.NopCloser(bytes.NewReader(nil)),
			Request: req,
		}, nil
	}

	t.bytesServed.Add(int64(len(body)))
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header: http.Header{
			"Content-Type":  {contentType},
			"Cache-Control": {cacheControl},
			"ETag":          {etag},
		},
		Body:    io.NopCloser(bytes.NewReader(body)),
		Request: req,
	}, nil
}

func sniffContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".css":
		return "text/css"
	case ".png":
		return "image/png"
	case ".js":
		return "text/javascript"
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

func runResourceLoad(ctx context.Context, cfg Config, width, height int) (Result, error) {
	cacheState := strings.ToLower(strings.TrimSpace(cfg.CacheState))
	if cacheState == "" {
		cacheState = "cold"
	}
	if cacheState != "cold" && cacheState != "warm" {
		return Result{}, fmt.Errorf("bench: invalid cache state %q (want cold or warm)", cacheState)
	}
	samples := cfg.Samples
	if samples <= 0 {
		samples = 30
	}

	fixturePath := cfg.FixturePath
	var htmlBytes []byte
	if fixturePath != "" {
		if raw, err := os.ReadFile(fixturePath); err == nil {
			htmlBytes = raw
		}
	}
	if len(htmlBytes) == 0 {
		fixturePath = "bundled:fixture-c"
		htmlBytes = []byte(bundledFixtureC)
	}

	res := baseResult(cfg, fixturePath, htmlBytes, cacheState, samples)
	tr, err := newFixtureAssetTransport(cfg.FixturePath, htmlBytes)
	if err != nil {
		return res, err
	}

	docURL, err := url.Parse("https://a.test/assets/index.html")
	if err != nil {
		return res, err
	}
	origin, err := policy.OriginFromURL(docURL)
	if err != nil {
		return res, err
	}
	owner, err := policy.NewPersistentKey(1, origin)
	if err != nil {
		return res, err
	}

	loadOnce := func(cache *resource.HTTPCache) (bool, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, docURL.String(), nil)
		if err != nil {
			return false, err
		}
		resp, err := cache.Do(ctx, owner, tr, req)
		if err != nil {
			return false, err
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return false, err
		}
		if resp.StatusCode != http.StatusOK {
			return false, fmt.Errorf("unexpected status %d for %s", resp.StatusCode, docURL)
		}

		disc := resource.DiscoverHTML(string(body), docURL)
		var cssParts []string
		for _, sheet := range disc.Stylesheets {
			if sheet.Inline {
				cssParts = append(cssParts, sheet.CSS)
				continue
			}
			if sheet.URL == nil {
				continue
			}
			sreq, err := http.NewRequestWithContext(ctx, http.MethodGet, sheet.URL.String(), nil)
			if err != nil {
				return false, err
			}
			sresp, err := cache.Do(ctx, owner, tr, sreq)
			if err != nil {
				return false, err
			}
			sb, err := io.ReadAll(sresp.Body)
			_ = sresp.Body.Close()
			if err != nil {
				return false, err
			}
			cssParts = append(cssParts, string(sb))
		}

		seenImg := make(map[string]bool)
		for _, img := range disc.Images {
			if img.URL == nil {
				continue
			}
			key := img.URL.String()
			if seenImg[key] {
				continue
			}
			seenImg[key] = true
			ireq, err := http.NewRequestWithContext(ctx, http.MethodGet, key, nil)
			if err != nil {
				return false, err
			}
			iresp, err := cache.Do(ctx, owner, tr, ireq)
			if err != nil {
				return false, err
			}
			_, err = io.Copy(io.Discard, iresp.Body)
			_ = iresp.Body.Close()
			if err != nil {
				return false, err
			}
		}

		doc, err := document.Parse(string(body))
		if err != nil {
			return false, err
		}
		composed := doc.SerializeHTML()
		if len(cssParts) > 0 {
			composed = "<style>" + strings.Join(cssParts, "\n") + "</style>" + composed
		}
		page, err := render.NewSize(ctx, composed, width, height)
		if err != nil {
			return false, err
		}
		display := page.Probe().Display()
		if display == nil || len(display.Ops) == 0 {
			return false, nil
		}
		return true, nil
	}

	var sharedCache *resource.HTTPCache
	var baseReqs, baseBytes int64
	var baseStats resource.CacheStats
	if cacheState == "warm" {
		sharedCache = resource.NewHTTPCache(nil)
		if ok, err := loadOnce(sharedCache); err != nil || !ok {
			if err == nil {
				err = errors.New("bench: warm priming load produced no frame")
			}
			return res, err
		}
		baseReqs = tr.requests.Load()
		baseBytes = tr.bytesServed.Load()
		baseStats = sharedCache.Stats()
	}

	durations := make([]time.Duration, 0, samples)
	var totalHits, totalRevals int64
	for i := 1; i <= samples; i++ {
		cache := sharedCache
		if cacheState == "cold" {
			cache = resource.NewHTTPCache(nil)
		}
		t0 := time.Now()
		ok, err := loadOnce(cache)
		elapsed := time.Since(t0)
		if err != nil {
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: err.Error()})
			continue
		}
		if !ok || cfg.InjectFrameDrop == i {
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: "missing or dropped frame"})
			continue
		}
		if cacheState == "cold" {
			st := cache.Stats()
			totalHits += st.Hits
			totalRevals += st.Revalidations
		}
		durations = append(durations, elapsed)
	}

	if cacheState == "warm" {
		st := sharedCache.Stats()
		totalHits = st.Hits - baseStats.Hits
		totalRevals = st.Revalidations - baseStats.Revalidations
	}

	res.Requests = tr.requests.Load() - baseReqs
	res.ReceivedBytes = tr.bytesServed.Load() - baseBytes
	res.CacheHits = totalHits
	res.Revalidations = totalRevals
	res.VisualEquivalent = res.FailedSamples == 0

	if err := finalizeSamples(&res, durations); err != nil {
		return res, err
	}
	return res, nil
}

// --- Scenario 2: click-to-present (P11.03) ---

func runClickToPresent(ctx context.Context, cfg Config, width, height int) (Result, error) {
	samples := cfg.Samples
	if samples <= 0 {
		samples = 50
	}
	cacheState := strings.ToLower(strings.TrimSpace(cfg.CacheState))
	if cacheState == "" {
		cacheState = "warm"
	}

	d2HTML, capFixture, err := browser.LoadChapter("/d2")
	if err != nil {
		return Result{}, fmt.Errorf("bench: load D2 fixture: %w", err)
	}
	fixturePath := cfg.FixturePath
	fixtureBytes := []byte(d2HTML)
	if fixturePath != "" {
		if raw, rerr := os.ReadFile(fixturePath); rerr == nil {
			fixtureBytes = raw
		}
	} else {
		fixturePath = "bundled:/d2"
	}
	res := baseResult(cfg, fixturePath, fixtureBytes, cacheState, samples)

	type counterHarness struct {
		doc    *document.Document
		evLoop *loop.Loop
		reg    *loop.ListenerRegistry
		rt     *script.Runtime
		page   *ownframe.Page
		view   *render.LiveView
		button *document.Node
	}

	newHarness := func() (*counterHarness, error) {
		doc, err := document.Parse(d2HTML)
		if err != nil {
			return nil, err
		}
		evLoop := loop.New(1, nil)
		reg := loop.NewListenerRegistry()
		trust := script.NewTrustPolicy()
		rt, err := script.NewRuntime(capFixture, doc, evLoop, reg, trust, script.Options{})
		if err != nil {
			return nil, err
		}
		scripts := script.ExtractScripts(doc)
		if diags := rt.RunClassicScripts(ctx, "https://a.test/d2", scripts); len(diags) > 0 {
			rt.Dispose()
			return nil, fmt.Errorf("bench: D2 script diagnostic: %s", diags[0].Message)
		}
		page, err := render.NewSize(ctx, "<body></body>", width, height)
		if err != nil {
			rt.Dispose()
			return nil, err
		}
		view := render.NewLiveView(page, doc, nil)
		if _, err := view.Sync(ctx); err != nil {
			rt.Dispose()
			return nil, err
		}
		btn := doc.GetElementByID("inc")
		if btn == nil {
			rt.Dispose()
			return nil, errors.New("bench: D2 fixture missing #inc button")
		}
		return &counterHarness{
			doc:    doc,
			evLoop: evLoop,
			reg:    reg,
			rt:     rt,
			page:   page,
			view:   view,
			button: btn,
		}, nil
	}

	incH, err := newHarness()
	if err != nil {
		return res, err
	}
	defer incH.rt.Dispose()

	ctrlH, err := newHarness()
	if err != nil {
		return res, err
	}
	defer ctrlH.rt.Dispose()

	// Step 1: Verify visual/display-list equivalence between incremental patch
	// and full-render control on a matched click before collecting timings.
	if _, err := incH.rt.DispatchClick(ctx, incH.button); err != nil {
		return res, err
	}
	incH.evLoop.RunDue()
	if _, err := incH.view.Sync(ctx); err != nil {
		return res, err
	}

	if _, err := ctrlH.rt.DispatchClick(ctx, ctrlH.button); err != nil {
		return res, err
	}
	ctrlH.evLoop.RunDue()
	if err := render.SyncDocument(ctx, ctrlH.page, ctrlH.doc); err != nil {
		return res, err
	}

	incText := displayText(incH.page.Probe().Display())
	ctrlText := displayText(ctrlH.page.Probe().Display())
	if incText == "" || incText != ctrlText || !strings.Contains(incText, "1") {
		res.VisualEquivalent = false
		return res, fmt.Errorf("bench: incremental vs full-render mismatch: incremental=%q control=%q", incText, ctrlText)
	}
	res.VisualEquivalent = true

	// Step 2: Measure incremental click-to-present latency and allocations.
	durations := make([]time.Duration, 0, samples)
	var totalAllocs, totalBytes uint64
	var beforeMS, afterMS runtime.MemStats

	for i := 1; i <= samples; i++ {
		runtime.ReadMemStats(&beforeMS)
		t0 := time.Now()
		if _, err := incH.rt.DispatchClick(ctx, incH.button); err != nil {
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: err.Error()})
			continue
		}
		incH.evLoop.RunDue()
		outcome, err := incH.view.Sync(ctx)
		elapsed := time.Since(t0)
		runtime.ReadMemStats(&afterMS)

		if err != nil {
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: err.Error()})
			continue
		}
		disp := incH.page.Probe().Display()
		wantNum := strconv.Itoa(i + 1)
		if disp == nil || !strings.Contains(displayText(disp), wantNum) || cfg.InjectFrameDrop == i {
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: "missing or stale counter frame"})
			continue
		}
		if outcome == render.PatchRebuilt {
			res.FullRedrawCount++
		}
		if afterMS.Mallocs >= beforeMS.Mallocs {
			totalAllocs += afterMS.Mallocs - beforeMS.Mallocs
		}
		if afterMS.TotalAlloc >= beforeMS.TotalAlloc {
			totalBytes += afterMS.TotalAlloc - beforeMS.TotalAlloc
		}
		durations = append(durations, elapsed)
	}

	// Step 3: Measure full-render control on matched clicks.
	ctrlSamples := min(samples, 20)
	ctrlDurations := make([]time.Duration, 0, ctrlSamples)
	for i := 1; i <= ctrlSamples; i++ {
		t0 := time.Now()
		if _, err := ctrlH.rt.DispatchClick(ctx, ctrlH.button); err != nil {
			return res, err
		}
		ctrlH.evLoop.RunDue()
		if err := render.SyncDocument(ctx, ctrlH.page, ctrlH.doc); err != nil {
			return res, err
		}
		ctrlDurations = append(ctrlDurations, time.Since(t0))
	}
	if ctrlMed, err := Median(ctrlDurations); err == nil {
		res.ControlMedianMs = durationMs(ctrlMed)
	}
	if ctrlP95, err := P95(ctrlDurations); err == nil {
		res.ControlP95Ms = durationMs(ctrlP95)
	}

	if len(durations) > 0 {
		res.AllocsPerAction = float64(totalAllocs) / float64(len(durations))
		res.BytesPerAction = float64(totalBytes) / float64(len(durations))
	}

	if err := finalizeSamples(&res, durations); err != nil {
		return res, err
	}
	return res, nil
}

func displayText(d *ownframe.Display) string {
	if d == nil {
		return ""
	}
	var b strings.Builder
	for _, op := range d.Ops {
		if op.Kind == ownframe.DisplayOpText {
			b.WriteString(op.Text)
		}
	}
	return b.String()
}

type localStorageAdapter struct {
	store *session.StorageStore
	key   policy.PersistentKey
}

func (a localStorageAdapter) GetItem(k string) (string, bool) { return a.store.GetLocal(a.key, k) }
func (a localStorageAdapter) SetItem(k, v string) error       { return a.store.SetLocal(a.key, k, v) }
func (a localStorageAdapter) RemoveItem(k string) error       { return a.store.RemoveLocal(a.key, k) }
func (a localStorageAdapter) Clear() error                    { return a.store.ClearLocal(a.key) }
func (a localStorageAdapter) Keys() []string                  { return a.store.LocalKeys(a.key) }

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

// --- Scenario 3: tab-lifecycle (P11.04) ---

func runTabLifecycle(ctx context.Context, cfg Config, width, height int) (Result, error) {
	samples := cfg.Samples
	if samples <= 0 {
		samples = 50
	}
	cacheState := strings.ToLower(strings.TrimSpace(cfg.CacheState))
	if cacheState == "" {
		cacheState = "warm"
	}
	observeDur := cfg.IdleObserve
	if observeDur <= 0 {
		observeDur = 100 * time.Millisecond
	}

	todoHTML, capFixture, err := browser.LoadChapter("/todo/")
	if err != nil {
		return Result{}, fmt.Errorf("bench: load todo fixture: %w", err)
	}
	fixturePath := cfg.FixturePath
	fixtureBytes := []byte(todoHTML)
	if fixturePath != "" {
		if raw, rerr := os.ReadFile(fixturePath); rerr == nil {
			fixtureBytes = raw
		}
	} else {
		fixturePath = "bundled:/todo/"
	}
	res := baseResult(cfg, fixturePath, fixtureBytes, cacheState, samples)

	prof, err := session.OpenProfile(session.ProfileConfig{
		ID:        1,
		Ephemeral: true,
	})
	if err != nil {
		return res, err
	}
	todoURL, err := url.Parse("https://a.test/todo/")
	if err != nil {
		return res, err
	}
	origin, err := policy.OriginFromURL(todoURL)
	if err != nil {
		return res, err
	}
	pk, err := prof.PersistentKey(origin)
	if err != nil {
		return res, err
	}
	localBackend := localStorageAdapter{store: prof.Storage, key: pk}

	durations := make([]time.Duration, 0, samples)
	for i := 1; i <= samples; i++ {
		t0 := time.Now()
		tabID := uint64(i)
		sk, err := prof.SessionKey(tabID, origin)
		if err != nil {
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: err.Error()})
			continue
		}
		doc, err := document.Parse(todoHTML)
		if err != nil {
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: err.Error()})
			continue
		}
		evLoop := loop.New(tabID, nil)
		reg := loop.NewListenerRegistry()
		trust := script.NewTrustPolicy()
		rt, err := script.NewRuntime(capFixture, doc, evLoop, reg, trust, script.Options{
			Page: script.PageOptions{
				URL:            todoURL,
				Transport:      capFixture,
				LocalStorage:   localBackend,
				SessionStorage: sessionStorageAdapter{store: prof.Storage, key: sk},
			},
		})
		if err != nil {
			evLoop.Dispose()
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: err.Error()})
			continue
		}

		page, err := render.NewSize(ctx, "<body></body>", width, height)
		if err != nil {
			rt.Dispose()
			prof.Storage.ClearSessionTab(prof.ID, tabID)
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: err.Error()})
			continue
		}
		view := render.NewLiveView(page, doc, nil)
		if _, err := view.Sync(ctx); err != nil {
			rt.Dispose()
			prof.Storage.ClearSessionTab(prof.ID, tabID)
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: err.Error()})
			continue
		}
		disp := page.Probe().Display()

		// Close tab and tear down all per-tab state.
		rt.Dispose()
		evLoop.Dispose()
		reg.Clear()
		prof.Storage.ClearSessionTab(prof.ID, tabID)

		elapsed := time.Since(t0)
		if disp == nil || len(disp.Ops) == 0 || cfg.InjectFrameDrop == i {
			res.FailedSamples++
			res.ExcludedRuns = append(res.ExcludedRuns, ExcludedRun{Sample: i, Reason: "tab produced no frame"})
			continue
		}
		durations = append(durations, elapsed)
	}

	// Force GC and measure post-close retained memory and idle wakeups.
	runtime.GC()
	runtime.GC()

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	res.LiveHeapBytes = ms.HeapAlloc
	res.ParentRSSBytes = readSelfRSSBytes()
	res.ChildRSSBytes = 0
	res.IdleWakeupsPerSec = measureIdleWakeups(ctx, observeDur)
	res.VisualEquivalent = res.FailedSamples == 0

	if err := finalizeSamples(&res, durations); err != nil {
		return res, err
	}
	return res, nil
}

func readSelfRSSBytes() uint64 {
	raw, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize())
}

func measureIdleWakeups(ctx context.Context, d time.Duration) float64 {
	before, ok1 := readSelfContextSwitches()
	start := time.Now()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	elapsed := time.Since(start).Seconds()
	after, ok2 := readSelfContextSwitches()
	if !ok1 || !ok2 || elapsed <= 0 || after < before {
		return 0
	}
	return float64(after-before) / elapsed
}

func readSelfContextSwitches() (uint64, bool) {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, false
	}
	var total uint64
	var found bool
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "voluntary_ctxt_switches:") ||
			strings.HasPrefix(line, "nonvoluntary_ctxt_switches:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if v, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
					total += v
					found = true
				}
			}
		}
	}
	return total, found
}

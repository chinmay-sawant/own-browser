package compat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/script"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func manifestPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "testdata", "wpt", "manifest.json")
}

// P10.01 & P10.13: Load pinned manifest, verify required areas, and reject duplicate IDs before computing any percentage.
func TestManifestValidationAndDuplicateRejection(t *testing.T) {
	m, err := LoadManifest(manifestPath(t))
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.Revision.Commit == "" || m.Revision.Tag == "" {
		t.Fatalf("manifest missing pinned revision: %+v", m.Revision)
	}
	if len(m.Excluded) == 0 {
		t.Fatal("manifest must list excluded IDs with reasons")
	}

	requiredAreas := map[string]bool{
		"dom-nodes":    false,
		"events":       false,
		"html-parsing": false,
		"timers":       false,
		"url":          false,
		"fetch":        false,
		"css-reftests": false,
		"app-corpus":   false,
		"framework":    false,
	}
	for _, s := range m.Selected {
		if _, ok := requiredAreas[s.Area]; ok {
			requiredAreas[s.Area] = true
		}
	}
	for area, found := range requiredAreas {
		if !found {
			t.Errorf("manifest missing selected tests for required area %q", area)
		}
	}

	// P10.13: Feed duplicated ID to manifest validator -> must reject.
	dupManifest := *m
	dupManifest.Selected = append(append([]TestSpec(nil), m.Selected...), m.Selected[0])
	if err := ValidateManifest(&dupManifest); !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("ValidateManifest duplicate = %v, want ErrDuplicateID", err)
	}

	// P10.13: Feed duplicated observation ID to BuildReport -> must reject before computing any percentage.
	obs := []Observation{
		{ID: m.Selected[0].ID, Area: m.Selected[0].Area, Outcome: OutcomePass, Artifact: m.Selected[0].Fixture},
		{ID: m.Selected[0].ID, Area: m.Selected[0].Area, Outcome: OutcomeFail, Artifact: m.Selected[0].Fixture},
	}
	rep, err := BuildReport(m, obs, EkumaConformance{}, "")
	if !errors.Is(err, ErrDuplicateID) || rep != nil {
		t.Fatalf("BuildReport duplicate = (%v, %v), want (nil, ErrDuplicateID)", rep, err)
	}
}

// P10.02: Harness distinguishes pass, failure, timeout, crash, unsupported API, and harness error;
// run one known success and one intentional harness failure.
func TestHarnessOutcomesKnownSuccessAndIntentionalFailure(t *testing.T) {
	m, err := LoadManifest(manifestPath(t))
	if err != nil {
		t.Fatal(err)
	}
	subset := &Manifest{
		SchemaVersion:  m.SchemaVersion,
		Corpus:         m.Corpus,
		Revision:       m.Revision,
		EngineVersions: m.EngineVersions,
		BaseDir:        m.BaseDir,
		Selected: []TestSpec{
			m.Selected[0], // known success: wpt/dom/nodes/append-remove
			m.Selected[1], // intentional harness failure
		},
	}

	obs, raw, err := RunManifest(t.Context(), subset, HarnessConfig{
		InjectHarnessErr: map[string]string{
			m.Selected[1].ID: "intentional harness-error injection for P10.02 verification",
		},
	})
	if err != nil {
		t.Fatalf("RunManifest: %v", err)
	}
	rep, err := BuildReport(subset, obs, EkumaConformance{}, raw)
	if err != nil {
		t.Fatalf("BuildReport: %v", err)
	}
	if !rep.Complete {
		t.Fatalf("expected complete report, got missing=%v", rep.MissingIDs)
	}
	if rep.Total.Pass != 1 || rep.Total.HarnessError != 1 || rep.Total.Total != 2 {
		t.Fatalf("unexpected outcome counts: %+v", rep.Total)
	}

	// Verify all 7 Outcome enum values are recognized.
	for _, o := range []Outcome{
		OutcomePass, OutcomeFail, OutcomeTimeout, OutcomeCrash,
		OutcomeUnsupported, OutcomeHarnessError, OutcomeSkipped,
	} {
		if !o.Valid() {
			t.Errorf("outcome %q reported invalid", o)
		}
	}
}

// P10.01, P10.04, P10.06, P10.07, P10.G: Execute full local WPT + app + framework corpus,
// verify raw denominators (including unsupported/skipped), separate Ekuma counters, and sorted JSON output.
func TestCorpusExecutionAndReport(t *testing.T) {
	m, err := LoadManifest(manifestPath(t))
	if err != nil {
		t.Fatal(err)
	}

	obs, raw, err := RunManifest(t.Context(), m, HarnessConfig{
		Width:   960,
		Height:  640,
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("RunManifest: %v", err)
	}

	ekuma := RunEkumaSuite(t.Context())
	if ekuma.Total == 0 || ekuma.Pass != ekuma.Total {
		t.Fatalf("Ekuma language conformance failed: %+v", ekuma)
	}

	rep, err := BuildReport(m, obs, ekuma, raw)
	if err != nil {
		t.Fatalf("BuildReport: %v", err)
	}
	if !rep.Complete {
		t.Fatalf("expected complete run, missing: %v", rep.MissingIDs)
	}
	if rep.Total.Total != len(m.Selected) {
		t.Fatalf("raw denominator total=%d, want %d", rep.Total.Total, len(m.Selected))
	}
	if rep.Total.Unsupported < 1 {
		t.Fatalf("expected unsupported case (shadow DOM) in raw denominator, got %+v", rep.Total)
	}
	if rep.Total.Pass == rep.Total.Total {
		t.Fatalf("expected unsupported APIs to lower compatibility percentage below 100%%, got %+v", rep.Total)
	}
	if rep.Total.Fail != 0 || rep.Total.Crash != 0 || rep.Total.Timeout != 0 || rep.Total.HarnessError != 0 {
		t.Fatalf("unexpected failures/crashes/timeouts: %+v\nraw:\n%s", rep.Total, raw)
	}

	// Verify the Step 4 WPT fixtures are included in the manifest and pass.
	step4IDs := map[string]bool{
		"wpt/webapi/globals":         false,
		"wpt/dom/nodes/manipulation": false,
		"wpt/css/selectors/level4":   false,
		"wpt/events/custom-events":   false,
	}
	for _, ob := range rep.Observations {
		if _, ok := step4IDs[ob.ID]; ok {
			step4IDs[ob.ID] = true
			if ob.Outcome != OutcomePass {
				t.Errorf("Step 4 fixture %q outcome = %q, want %q (detail=%q)", ob.ID, ob.Outcome, OutcomePass, ob.Detail)
			}
		}
	}
	for id, found := range step4IDs {
		if !found {
			t.Errorf("Step 4 fixture %q missing from manifest/report observations", id)
		}
	}

	// Verify observations are strictly sorted by ID.
	for i := 1; i < len(rep.Observations); i++ {
		if rep.Observations[i-1].ID >= rep.Observations[i].ID {
			t.Fatalf("observations not sorted: %q >= %q", rep.Observations[i-1].ID, rep.Observations[i].ID)
		}
	}

	// Verify failure routing table (P10.07).
	if r := RouteFailure(DiffParsedChildren); !strings.Contains(r.Owner, "blinkless") {
		t.Fatalf("unexpected parser route: %+v", r)
	}
	if r := RouteFailure(DiffPaintImage); !strings.Contains(r.Owner, "skialess") {
		t.Fatalf("unexpected paint route: %+v", r)
	}
	if r := RouteFailure(DiffEventDispatch); !strings.Contains(r.Owner, "ownframe") {
		t.Fatalf("unexpected event route: %+v", r)
	}

	encoded, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	t.Logf("Phase 10 Compatibility Summary: total=%d pass=%d unsupported=%d fail=%d pct=%.1f%% ekuma=%d/%d\n%s",
		rep.Total.Total, rep.Total.Pass, rep.Total.Unsupported, rep.Total.Fail,
		*rep.Total.CompatibilityPct, rep.Ekuma.Pass, rep.Ekuma.Total, string(encoded))
}

// P10.14: Drop one selected result during a simulated child crash; mark run incomplete and preserve raw output.
func TestIncompleteRunOnSimulatedChildCrash(t *testing.T) {
	m, err := LoadManifest(manifestPath(t))
	if err != nil {
		t.Fatal(err)
	}
	droppedID := m.Selected[2].ID
	obs, raw, err := RunManifest(t.Context(), m, HarnessConfig{
		SimulateDropIDs: map[string]bool{droppedID: true},
	})
	if err != nil {
		t.Fatalf("RunManifest: %v", err)
	}
	rep, err := BuildReport(m, obs, EkumaConformance{}, raw)
	if err != nil {
		t.Fatalf("BuildReport: %v", err)
	}
	if rep.Complete {
		t.Fatal("expected report to be marked incomplete after dropped result")
	}
	if len(rep.MissingIDs) != 1 || rep.MissingIDs[0] != droppedID {
		t.Fatalf("missing IDs = %v, want [%s]", rep.MissingIDs, droppedID)
	}
	if rep.Total.CompatibilityPct != nil {
		t.Fatalf("incomplete run must not publish a compatibility percentage, got %v", *rep.Total.CompatibilityPct)
	}
	if !strings.Contains(rep.RawOutput, "[child-crash] dropped result for "+droppedID) {
		t.Fatalf("raw output did not preserve child crash trace:\n%s", rep.RawOutput)
	}
}

// P10.15: Run the delegated click fixture at two viewport widths; compare event target, painted result, and target rectangle.
func TestDelegatedClickTwoViewports(t *testing.T) {
	fixtureFile := filepath.Join(repoRoot(t), "testdata", "wpt", "fixtures", "delegated-click.html")
	raw, err := os.ReadFile(fixtureFile)
	if err != nil {
		t.Fatal(err)
	}

	viewports := [][2]int{{960, 640}, {480, 640}}
	for _, vp := range viewports {
		res, err := RunDelegatedClick(t.Context(), string(raw), vp[0], vp[1])
		if err != nil {
			t.Fatalf("RunDelegatedClick(%dx%d): %v", vp[0], vp[1], err)
		}
		if res.SpanClickOutput != "label / app" {
			t.Errorf("%dx%d: span click = %q, want %q", vp[0], vp[1], res.SpanClickOutput, "label / app")
		}
		if res.ButtonPaddingOutput != "save / app" {
			t.Errorf("%dx%d: button padding click = %q, want %q", vp[0], vp[1], res.ButtonPaddingOutput, "save / app")
		}
		if res.SpanBox.W <= 0 || res.SpanBox.H <= 0 || res.ButtonBox.W <= res.SpanBox.W {
			t.Errorf("%dx%d: unexpected target rectangles span=%+v button=%+v", vp[0], vp[1], res.SpanBox, res.ButtonBox)
		}
		t.Logf("Viewport %dx%d: span=%+v button=%+v outputs=(%q, %q)",
			vp[0], vp[1], res.SpanBox, res.ButtonBox, res.SpanClickOutput, res.ButtonPaddingOutput)
	}
}

// P10.05 & P10.16: Pinned local React-compatible counter exercises render, update, and unmount,
// and surfaces the first missing React DOM API (document.createComment) with its minimal HTML reproduction.
func TestReactCounterAndMinimalRepro(t *testing.T) {
	m, err := LoadManifest(manifestPath(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Bundles) == 0 || m.Bundles[0].License != "MIT" {
		t.Fatalf("expected pinned MIT bundle record in manifest, got %+v", m.Bundles)
	}

	counterPath := filepath.Join(m.BaseDir, "fixtures", "react-counter.html")
	counterHTML, err := os.ReadFile(counterPath)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := RunPageFixture(t.Context(), string(counterHTML), RunOptions{
		URL: "https://a.test/todo/react-counter.html",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if got := strings.TrimSpace(sess.Doc.GetElementByID("lifecycle").TextContent()); got != "LIFECYCLE_PASS" {
		t.Fatalf("React counter lifecycle = %q, want LIFECYCLE_PASS", got)
	}
	counterStatus := strings.TrimSpace(sess.Doc.GetElementByID("status").TextContent())
	if counterStatus != "PASS" {
		t.Fatalf("React DOM probe = %q, want PASS", counterStatus)
	}

	// P10.16: Verify the minimal HTML reproduction now passes with document.createComment implemented.
	reproPath := filepath.Join(m.BaseDir, "fixtures", "repro-create-comment.html")
	reproHTML, err := os.ReadFile(reproPath)
	if err != nil {
		t.Fatal(err)
	}
	reproSess, err := RunPageFixture(t.Context(), string(reproHTML), RunOptions{
		URL: "https://a.test/todo/repro-create-comment.html",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reproSess.Close()

	if got := strings.TrimSpace(reproSess.Doc.GetElementByID("status").TextContent()); got != "PASS" {
		t.Fatalf("minimal repro status = %q, want PASS", got)
	}
}

// P10.08: Node selection highlight bounds after scroll, sanitized request timing, and console error capture.
func TestDevToolsHighlightAfterScrollAndSanitizedTiming(t *testing.T) {
	const html = `<!doctype html>
<html>
<head><style>body{margin:0}#spacer{height:300px}#target{width:140px;height:40px}</style></head>
<body>
  <div id="spacer"></div>
  <div id="target">Inspect me</div>
  <script>
    console.log("devtools-ready");
    throw new Error("boom-for-devtools");
  </script>
</body>
</html>`
	sess, err := RunPageFixture(t.Context(), html, RunOptions{Width: 800, Height: 600})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	target := sess.Doc.GetElementByID("target")
	before, ok := NodeHighlightBounds(sess.View, target, 0, 0)
	if !ok || before.W <= 0 || before.H <= 0 {
		t.Fatalf("NodeHighlightBounds before scroll = (%+v, %v)", before, ok)
	}
	after, ok := NodeHighlightBounds(sess.View, target, 0, 120)
	if !ok {
		t.Fatal("NodeHighlightBounds after scroll returned false")
	}
	if after.Y != before.Y-120 || after.W != before.W || after.H != before.H {
		t.Fatalf("highlight bounds did not shift by scrollY=120: before=%+v after=%+v", before, after)
	}

	// Verify console log & script error capture.
	if logs := sess.Runtime.Console().Entries(); len(logs) != 1 || logs[0] != "devtools-ready" {
		t.Fatalf("console entries = %q, want [devtools-ready]", logs)
	}
	if len(sess.Diagnostics) == 0 || !strings.Contains(sess.Diagnostics[0].Message, "boom-for-devtools") {
		t.Fatalf("expected captured script diagnostic, got %+v", sess.Diagnostics)
	}

	// Verify sanitized request timing strips credentials, query tokens, and fragments.
	timing := SanitizeRequestTiming("https://alice:s3cr3t@a.test/api/items?token=xyz#frag", "get", 200, 18*time.Millisecond)
	if timing.URL != "https://a.test/api/items" || timing.Method != "GET" || timing.Status != 200 || timing.DurationMs != 18 {
		t.Fatalf("unexpected sanitized timing: %+v", timing)
	}
}

// P10.09: Verify release build config disables debug listener by default.
func TestReleaseConfigDisablesDebugListenerByDefault(t *testing.T) {
	cfg := DefaultReleaseConfig()
	if cfg.DevTools || cfg.DebugListener {
		t.Fatalf("release default must disable DevTools and DebugListener: %+v", cfg)
	}
	mainGo := filepath.Join(repoRoot(t), "cmd", "own-browser", "main.go")
	if err := AuditReleaseMain(mainGo); err != nil {
		t.Fatalf("AuditReleaseMain: %v", err)
	}
}

// P10.10: Keyboard-only focus order and 200% zoom overlap/clipping check.
func TestKeyboardFocusOrderAndZoom200(t *testing.T) {
	const html = `<!doctype html>
<html>
<head>
  <style>
    body { margin: 8px; font-family: sans-serif; }
    .row { display: block; margin-bottom: 12px; }
    a, button, input { display: block; margin-bottom: 8px; max-width: 240px; }
  </style>
</head>
<body>
  <input id="addr" type="text" value="https://a.test">
  <a id="link1" href="#top">Home</a>
  <button id="disabled-btn" disabled>Disabled</button>
  <button id="skip-btn" tabindex="-1">Skip</button>
  <button id="tab-first" tabindex="1">First Priority</button>
  <button id="save-btn">Save</button>
</body>
</html>`

	doc, err := document.Parse(html)
	if err != nil {
		t.Fatal(err)
	}
	order := FocusableOrder(doc)
	gotIDs := make([]string, len(order))
	for i, f := range order {
		gotIDs[i] = f.ID
	}
	wantIDs := []string{"tab-first", "addr", "link1", "save-btn"}
	if strings.Join(gotIDs, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("FocusableOrder = %v, want %v", gotIDs, wantIDs)
	}

	audit, err := CheckZoomOverlap(t.Context(), html, 960, 640, 2.0)
	if err != nil {
		t.Fatalf("CheckZoomOverlap: %v", err)
	}
	if audit.EffectiveWidth != 480 || audit.CheckedNodes < 4 {
		t.Fatalf("unexpected zoom audit metadata: %+v", audit)
	}
	if len(audit.Issues) != 0 {
		t.Fatalf("unexpected clipping/overlap at 200%% zoom: %+v", audit.Issues)
	}
}

// P10.11: Accessibility snapshot compares role, name, state, focus and guarantees password values NEVER appear.
func TestAccessibilitySnapshotRedactsPassword(t *testing.T) {
	formPath := filepath.Join(repoRoot(t), "testdata", "wpt", "fixtures", "app-form.html")
	raw, err := os.ReadFile(formPath)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := document.Parse(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	focused := doc.GetElementByID("secret")
	snap := BuildAXSnapshot(doc, focused, runtime.GOOS)

	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "s3cr3t-pass") {
		t.Fatalf("password value leaked into accessibility snapshot: %s", string(data))
	}

	var foundPassword, foundUsername, foundCheckbox bool
	var walk func(n AXNode)
	walk = func(n AXNode) {
		switch n.ID {
		case "secret":
			foundPassword = true
			if n.Role != "textbox" || n.Name != "Password" || !n.Focused || n.Value != "" {
				t.Errorf("unexpected password AXNode: %+v", n)
			}
		case "username":
			foundUsername = true
			if n.Role != "textbox" || n.Name != "Username" || n.Value != "alice" {
				t.Errorf("unexpected username AXNode: %+v", n)
			}
		case "notify":
			foundCheckbox = true
			if n.Role != "checkbox" || n.Name != "Email notifications" {
				t.Errorf("unexpected checkbox AXNode: %+v", n)
			}
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(snap.Root)
	if !foundPassword || !foundUsername || !foundCheckbox {
		t.Fatalf("missing expected AX nodes: password=%v username=%v checkbox=%v", foundPassword, foundUsername, foundCheckbox)
	}
}

// P10.12: Multilingual composition, UTF-8-safe selection, and copy via isolated clipboard test double.
func TestMultilingualCompositionAndIsolatedClipboard(t *testing.T) {
	var session CompositionSession
	clip := &ClipboardDouble{}

	session.Start()
	session.Update("にほんご")
	session.Commit("日本語テスト ")
	session.Start()
	session.Update("नम")
	session.Commit("नमस्ते ")
	session.Commit("مرحبا 🚀")

	if !utf8.ValidString(session.Text()) {
		t.Fatalf("composed buffer is not valid UTF-8: %q", session.Text())
	}

	// Select "日本語テスト" (first 6 runes) and copy into isolated clipboard double.
	session.Select(0, 6)
	copied := session.CopyTo(clip)
	if copied != "日本語テスト" || clip.Read() != "日本語テスト" || clip.Writes() != 1 {
		t.Fatalf("first copy = (%q, %q, %d), want 日本語テスト", copied, clip.Read(), clip.Writes())
	}

	// Select Devanagari + Arabic + emoji tail and copy again.
	totalRunes := utf8.RuneCountInString(session.Text())
	session.Select(7, totalRunes)
	copied2 := session.CopyTo(clip)
	if !strings.Contains(copied2, "नमस्ते") || !strings.Contains(copied2, "مرحبا") || !strings.Contains(copied2, "🚀") {
		t.Fatalf("multilingual selection = %q", copied2)
	}
	if clip.Read() != copied2 || clip.Writes() != 2 {
		t.Fatalf("isolated clipboard state = (%q, %d)", clip.Read(), clip.Writes())
	}

	session.RecordUnsupportedPath("linux/headless: native IBus/Fcitx preedit window not available without desktop IME")
	if len(session.Unsupported) != 1 {
		t.Fatalf("expected unsupported platform path to be recorded separately")
	}

	// Ensure unused import guard for script.Diagnostic is satisfied via TestDevToolsHighlightAfterScrollAndSanitizedTiming.
	var _ script.Diagnostic
	var _ context.Context
}

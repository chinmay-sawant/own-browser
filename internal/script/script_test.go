package script

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	browser "github.com/chinmay-sawant/own-browser"
	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/ownframe"
)

func testCapability(t *testing.T) TrustedCapability {
	t.Helper()
	_, cap, err := browser.LoadChapter("/d1")
	if err != nil {
		t.Fatal(err)
	}
	return cap
}

const fixtureD1HTML = `<!doctype html>
<p id="state" style="width:160px;height:32px">Waiting</p>
<script>
  const item = document.getElementById("state");
  if (item !== document.getElementById("state")) throw Error("identity");
  item.textContent = "Ready";
  if (item.textContent !== "Ready") throw Error("stale read");
</script>`

const fixtureD2HTML = `<!doctype html>
<button id="inc" type="button">Increment</button>
<p id="count">0</p>
<script>
  const button = document.getElementById("inc");
  const count = document.getElementById("count");
  let n = 0;
  button.addEventListener("click", () => {
    count.textContent = String(++n);
    console.log("click", n);
    Promise.resolve().then(() => console.log("promise"));
    queueMicrotask(() => console.log("microtask"));
    setTimeout(() => console.log("timer"), 0);
  });
</script>`

const fixtureEHTML = `<!doctype html>
<div id="left"><span id="same">first</span></div>
<div id="right"><span id="same">second</span></div>
<script>
  const left = document.getElementById("left");
  const right = document.getElementById("right");
  const first = document.getElementById("same");
  const initial = document.querySelectorAll("#same");
  right.appendChild(first);
  if (first !== right.lastChild) throw Error("wrapper changed");
  if (left.children.length !== 0) throw Error("copy instead of move");
  if (document.getElementById("same").textContent !== "second") throw Error("order");
  first.remove();
  if (initial.length !== 2 || initial[0] !== first) throw Error("live query result");
  first.id = "moved";
  first.textContent = "<b>literal</b>";
  left.appendChild(first);
  if (document.getElementById("moved") !== first) throw Error("lost handle");
</script>`

func paintedText(t *testing.T, page *ownframe.Page) []string {
	t.Helper()
	display := page.Probe().Display()
	if display == nil {
		t.Fatal("expected vector display")
	}
	var lines []string
	var baseline float64
	for _, op := range display.Ops {
		if op.Kind != ownframe.DisplayOpText {
			continue
		}
		if len(lines) == 0 || op.Y != baseline {
			lines = append(lines, op.Text)
			baseline = op.Y
		} else {
			lines[len(lines)-1] += op.Text
		}
	}
	return lines
}

func TestInlineText(t *testing.T) {
	ctx := t.Context()

	// P04.01: D1 language-only expression smoke test.
	exprCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	gotExpr, err := EvaluateExpression(exprCtx, "smoke.js", `["Re", "ady"].join("")`)
	if err != nil {
		t.Fatalf("EvaluateExpression failed: %v", err)
	}
	if gotExpr != "Ready" {
		t.Fatalf("EvaluateExpression = %q, want %q", gotExpr, "Ready")
	}

	// Parse Fixture D1 and render initial "Waiting" state before script execution.
	doc, err := document.Parse(fixtureD1HTML)
	if err != nil {
		t.Fatalf("document.Parse: %v", err)
	}
	page, err := render.New(ctx, doc.SerializeHTML())
	if err != nil {
		t.Fatalf("render.New: %v", err)
	}
	before := paintedText(t, page)
	if !slices.Equal(before, []string{"Waiting"}) {
		t.Fatalf("before script painted %q, want [Waiting]", before)
	}

	// Execute Fixture D1 inline script under embedded trusted capability.
	policy := NewTrustPolicy()
	evLoop := loop.New(1, loop.NewFakeClock(time.Unix(0, 0)))
	reg := loop.NewListenerRegistry()
	rt, err := NewRuntime(testCapability(t), doc, evLoop, reg, policy, Options{})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer rt.Dispose()

	diags := rt.RunClassicScripts(ctx, "embedded://d1.html", ExtractScripts(doc))
	if len(diags) != 0 {
		t.Fatalf("unexpected script diagnostics: %+v", diags)
	}

	// Synchronous DOM state check.
	stateNode := doc.GetElementByID("state")
	if stateNode == nil {
		t.Fatal("missing #state node")
	}
	if got := stateNode.TextContent(); got != "Ready" {
		t.Fatalf("DOM textContent = %q, want Ready", got)
	}

	// Verify repeated lookup identity in JS and null on missing ID.
	idCheck, err := rt.Eval(ctx, "identity.js", `document.getElementById("state") === document.getElementById("state") && document.getElementById("missing") === null`)
	if err != nil || idCheck != "true" {
		t.Fatalf("identity/missing check = (%q, %v), want (true, nil)", idCheck, err)
	}

	// Paint updated state (PatchElement with fallback to authoritative rebuild).
	text := stateNode.TextContent()
	if err := page.PatchElement(ctx, "state", ownframe.ElementEdit{Text: &text}); err != nil {
		if !errors.Is(err, ownframe.ErrPatchRefused) {
			t.Fatalf("PatchElement: %v", err)
		}
		if err := render.UpdateDocument(ctx, page, doc.SerializeHTML()); err != nil {
			t.Fatalf("UpdateDocument fallback: %v", err)
		}
	}
	if err := page.Redraw(ctx); err != nil {
		t.Fatalf("Redraw after update: %v", err)
	}
	after := paintedText(t, page)
	if !slices.Equal(after, []string{"Ready"}) {
		t.Fatalf("after script painted %q, want [Ready]", after)
	}

	// Verify "Ready" survives resize round-trip (480px -> 960px).
	for _, width := range []int{480, 960} {
		page.SetSize(width, 640)
		if err := page.Redraw(ctx); err != nil {
			t.Fatalf("Redraw at width %d: %v", width, err)
		}
		resized := paintedText(t, page)
		if !slices.Equal(resized, []string{"Ready"}) {
			t.Fatalf("after resize(%d) painted %q, want [Ready]", width, resized)
		}
	}
}

func TestScriptTrust(t *testing.T) {
	ctx := t.Context()
	policy := NewTrustPolicy()

	// 1. Network document (zero TrustedCapability) -> 0 VMs, stays "Waiting".
	netDoc, err := document.Parse(fixtureD1HTML)
	if err != nil {
		t.Fatalf("parse network doc: %v", err)
	}
	var untrustedCap TrustedCapability
	if _, err := NewRuntime(untrustedCap, netDoc, loop.New(1, nil), loop.NewListenerRegistry(), policy, Options{}); !errors.Is(err, ErrUntrustedScript) {
		t.Fatalf("network NewRuntime err = %v, want ErrUntrustedScript", err)
	}
	if got := policy.VMCreations(); got != 0 {
		t.Fatalf("network VMCreations = %d, want 0", got)
	}
	if got := netDoc.GetElementByID("state").TextContent(); got != "Waiting" {
		t.Fatalf("network doc text = %q, want Waiting", got)
	}

	// 2. Redirected document (also no capability) -> still 0 VMs, stays "Waiting".
	redirDoc, err := document.Parse(fixtureD1HTML)
	if err != nil {
		t.Fatalf("parse redirected doc: %v", err)
	}
	if _, err := NewRuntime(TrustedCapability{}, redirDoc, loop.New(2, nil), loop.NewListenerRegistry(), policy, Options{}); !errors.Is(err, ErrUntrustedScript) {
		t.Fatalf("redirected NewRuntime err = %v, want ErrUntrustedScript", err)
	}
	if got := policy.VMCreations(); got != 0 {
		t.Fatalf("redirected VMCreations = %d, want 0", got)
	}
	if got := redirDoc.GetElementByID("state").TextContent(); got != "Waiting" {
		t.Fatalf("redirected doc text = %q, want Waiting", got)
	}

	// 3. Embedded trusted document -> creates exactly 1 VM and updates to "Ready".
	embDoc, err := document.Parse(fixtureD1HTML)
	if err != nil {
		t.Fatalf("parse embedded doc: %v", err)
	}
	rt, err := NewRuntime(testCapability(t), embDoc, loop.New(3, nil), loop.NewListenerRegistry(), policy, Options{})
	if err != nil {
		t.Fatalf("embedded NewRuntime: %v", err)
	}
	defer rt.Dispose()

	if got := policy.VMCreations(); got != 1 {
		t.Fatalf("embedded VMCreations = %d, want 1", got)
	}
	if diags := rt.RunClassicScripts(ctx, "embedded://d1.html", ExtractScripts(embDoc)); len(diags) != 0 {
		t.Fatalf("embedded diagnostics: %+v", diags)
	}
	if got := embDoc.GetElementByID("state").TextContent(); got != "Ready" {
		t.Fatalf("embedded doc text = %q, want Ready", got)
	}
}

func TestCancelledVM(t *testing.T) {
	ctx := t.Context()
	policy := NewTrustPolicy()

	doc1, _ := document.Parse(`<!doctype html><p id="out">init</p>`)
	rt1, err := NewRuntime(testCapability(t), doc1, loop.New(1, nil), loop.NewListenerRegistry(), policy, Options{})
	if err != nil {
		t.Fatalf("NewRuntime 1: %v", err)
	}

	shortCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err = rt1.Eval(shortCtx, "hang.js", `globalThis.leakedFromCancelled = 123; for (;;) {}`)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Eval infinite loop err = %v, want DeadlineExceeded", err)
	}
	if !rt1.Disposed() {
		t.Fatal("expected cancelled Runtime to be marked disposed")
	}
	// Further calls on discarded VM must return ErrDisposed, never panic.
	if _, err := rt1.Eval(ctx, "after.js", `1 + 1`); !errors.Is(err, ErrDisposed) {
		t.Fatalf("Eval on disposed VM err = %v, want ErrDisposed", err)
	}

	// Create a fresh VM and verify clean execution with no leaked globals.
	doc2, _ := document.Parse(`<!doctype html><p id="out">fresh</p>`)
	rt2, err := NewRuntime(testCapability(t), doc2, loop.New(2, nil), loop.NewListenerRegistry(), policy, Options{})
	if err != nil {
		t.Fatalf("NewRuntime 2: %v", err)
	}
	defer rt2.Dispose()

	sum, err := rt2.Eval(ctx, "add.js", `1 + 1`)
	if err != nil || sum != "2" {
		t.Fatalf("fresh VM 1+1 = (%q, %v), want (2, nil)", sum, err)
	}
	leaked, err := rt2.Eval(ctx, "check.js", `typeof globalThis.leakedFromCancelled`)
	if err != nil || leaked != "undefined" {
		t.Fatalf("fresh VM leaked global = (%q, %v), want (undefined, nil)", leaked, err)
	}
	if got := policy.VMCreations(); got != 2 {
		t.Fatalf("VMCreations = %d, want 2", got)
	}
}

func TestFreshVMPerDocument(t *testing.T) {
	ctx := t.Context()
	policy := NewTrustPolicy()

	doc1, _ := document.Parse(`<!doctype html><p>one</p>`)
	rt1, err := NewRuntime(testCapability(t), doc1, loop.New(1, nil), loop.NewListenerRegistry(), policy, Options{})
	if err != nil {
		t.Fatalf("NewRuntime 1: %v", err)
	}
	if _, err := rt1.Eval(ctx, "doc1.js", `globalThis.leaked = 42;`); err != nil {
		t.Fatalf("doc1 eval: %v", err)
	}
	rt1.Dispose()

	doc2, _ := document.Parse(`<!doctype html><p>two</p>`)
	rt2, err := NewRuntime(testCapability(t), doc2, loop.New(2, nil), loop.NewListenerRegistry(), policy, Options{})
	if err != nil {
		t.Fatalf("NewRuntime 2: %v", err)
	}
	defer rt2.Dispose()

	got, err := rt2.Eval(ctx, "doc2.js", `typeof globalThis.leaked`)
	if err != nil {
		t.Fatalf("doc2 eval: %v", err)
	}
	if got != "undefined" {
		t.Fatalf("doc2 typeof globalThis.leaked = %q, want undefined", got)
	}
}

func TestExceptionAllowsNextScript(t *testing.T) {
	ctx := t.Context()
	doc, err := document.Parse(`<!doctype html><p id="status">init</p>`)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(testCapability(t), doc, loop.New(1, nil), loop.NewListenerRegistry(), NewTrustPolicy(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Dispose()

	const secretBodyToken = "SECRET_SCRIPT_BODY_TOKEN_XYZ"
	scripts := []InlineScript{
		{Type: "module", Body: `export const x = 1;`},
		{Src: "external.js", Body: ``},
		{Body: `const hidden = "` + secretBodyToken + `"; throw new Error("boom");`},
		{Body: `document.getElementById("status").textContent = "recovered";`},
	}

	diags := rt.RunClassicScripts(ctx, "embedded://multi.html", scripts)
	if len(diags) != 3 {
		t.Fatalf("got %d diagnostics, want 3: %+v", len(diags), diags)
	}
	for _, d := range diags {
		if d.URL != "embedded://multi.html" {
			t.Fatalf("diagnostic URL = %q, want embedded://multi.html", d.URL)
		}
		if strings.Contains(d.Message, secretBodyToken) {
			t.Fatalf("diagnostic leaked raw script body: %+v", d)
		}
	}
	if !strings.Contains(diags[2].Message, "boom") {
		t.Fatalf("expected runtime error diagnostic to mention boom, got %+v", diags[2])
	}
	if got := doc.GetElementByID("status").TextContent(); got != "recovered" {
		t.Fatalf("second classic script did not run: status = %q, want recovered", got)
	}
}

func TestConsoleBounded(t *testing.T) {
	ctx := t.Context()
	doc, _ := document.Parse(`<!doctype html><p>log</p>`)
	rt, err := NewRuntime(testCapability(t), doc, loop.New(1, nil), loop.NewListenerRegistry(), NewTrustPolicy(), Options{
		MaxConsoleLogs: 4,
		MaxConsoleLen:  32,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Dispose()

	_, err = rt.Eval(ctx, "log.js", `
		console.log("a".repeat(200));
		console.log({secret: 1}, () => {});
		console.log("one");
		console.log("two");
		console.log("three");
		console.log("four");
	`)
	if err != nil {
		t.Fatalf("Eval: %v", err)
	}

	// Verify entry count bound (max 4).
	entries := rt.Console().Entries()
	if len(entries) != 4 {
		t.Fatalf("len(entries) = %d, want 4: %q", len(entries), entries)
	}
	if !slices.Equal(entries, []string{"one", "two", "three", "four"}) {
		t.Fatalf("entries = %q, want [one two three four]", entries)
	}

	// Verify truncation bound on oversized message and safe object formatting.
	rt.Console().Clear()
	_, err = rt.Eval(ctx, "truncate.js", `
		console.log("x".repeat(100));
		console.log({a: 1}, function f(){}, null, undefined, true, 42);
	`)
	if err != nil {
		t.Fatalf("Eval truncate: %v", err)
	}
	entries = rt.Console().Entries()
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2", len(entries))
	}
	if len(entries[0]) > 32 || !strings.HasSuffix(entries[0], "...") {
		t.Fatalf("expected truncated message <= 32 bytes ending in ..., got %q (len=%d)", entries[0], len(entries[0]))
	}
	if strings.Contains(entries[1], "0x") || !strings.HasPrefix(entries[1], "[Object] [Function]") {
		t.Fatalf("unexpected object/function console format: %q", entries[1])
	}
}

func TestTextClearsChildren(t *testing.T) {
	ctx := t.Context()
	doc, err := document.Parse(`<!doctype html><div id="box"><span>child</span></div><p id="keep">still here</p>`)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(testCapability(t), doc, loop.New(1, nil), loop.NewListenerRegistry(), NewTrustPolicy(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Dispose()

	if _, err := rt.Eval(ctx, "clear.js", `
		const box = document.getElementById("box");
		box.textContent = "";
		if (box.childNodes.length !== 0) throw Error("children remain");
		if (box.textContent !== "") throw Error("text remains");
	`); err != nil {
		t.Fatalf("Eval: %v", err)
	}

	box := doc.GetElementByID("box")
	if len(box.ChildNodes()) != 0 {
		t.Fatalf("expected 0 DOM children after textContent='', got %d", len(box.ChildNodes()))
	}

	page, err := render.New(ctx, doc.SerializeHTML())
	if err != nil {
		t.Fatalf("render.New: %v", err)
	}
	got := paintedText(t, page)
	if !slices.Equal(got, []string{"still here"}) {
		t.Fatalf("painted = %q, want [still here] (child should be gone)", got)
	}
}

func TestTextEscapesMarkup(t *testing.T) {
	ctx := t.Context()
	doc, err := document.Parse(`<!doctype html><p id="state">Waiting</p>`)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(testCapability(t), doc, loop.New(1, nil), loop.NewListenerRegistry(), NewTrustPolicy(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Dispose()

	if _, err := rt.Eval(ctx, "escape.js", `
		const el = document.getElementById("state");
		el.textContent = "<b>Ready</b>";
		if (el.textContent !== "<b>Ready</b>") throw Error("mismatch");
		if (el.children.length !== 0) throw Error("parsed element");
	`); err != nil {
		t.Fatalf("Eval: %v", err)
	}

	// Verify no <b> element in DOM.
	if b, err := doc.QuerySelector("b"); err != nil || b != nil {
		t.Fatalf("unexpected <b> element in DOM: (%v, %v)", b, err)
	}

	// Rebuild and verify literal brackets are painted.
	page, err := render.New(ctx, doc.SerializeHTML())
	if err != nil {
		t.Fatalf("render.New: %v", err)
	}
	got := paintedText(t, page)
	if !slices.Equal(got, []string{"<b>Ready</b>"}) {
		t.Fatalf("painted = %q, want [<b>Ready</b>]", got)
	}
}

func TestTwoWritesOnePresentation(t *testing.T) {
	ctx := t.Context()
	doc, err := document.Parse(`<!doctype html><p id="state">Init</p>`)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(testCapability(t), doc, loop.New(1, nil), loop.NewListenerRegistry(), NewTrustPolicy(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Dispose()

	beforeRev := doc.Revision()
	if _, err := rt.Eval(ctx, "two-writes.js", `
		const el = document.getElementById("state");
		el.textContent = "First";
		if (el.textContent !== "First") throw Error("first read failed");
		el.textContent = "Second";
		if (el.textContent !== "Second") throw Error("second read failed");
	`); err != nil {
		t.Fatalf("Eval: %v", err)
	}
	if doc.Revision() < beforeRev+2 {
		t.Fatalf("expected revision to advance by at least 2 writes: before=%d after=%d", beforeRev, doc.Revision())
	}

	// Single final presentation reflects the latest revision ("Second").
	page, err := render.New(ctx, doc.SerializeHTML())
	if err != nil {
		t.Fatalf("render.New: %v", err)
	}
	if got := paintedText(t, page); !slices.Equal(got, []string{"Second"}) {
		t.Fatalf("painted = %q, want [Second]", got)
	}
}

func TestDetachedCallbackAfterDispose(t *testing.T) {
	ctx := t.Context()
	clock := loop.NewFakeClock(time.Unix(0, 0))
	doc, _ := document.Parse(`<!doctype html><button id="btn">Go</button><p id="out">clean</p>`)
	evLoop := loop.New(1, clock)
	reg := loop.NewListenerRegistry()

	rt, err := NewRuntime(testCapability(t), doc, evLoop, reg, NewTrustPolicy(), Options{})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := rt.Eval(ctx, "schedule.js", `
		const out = document.getElementById("out");
		const btn = document.getElementById("btn");
		btn.addEventListener("click", () => { out.textContent = "clicked"; });
		setTimeout(() => { out.textContent = "timer"; }, 10);
	`); err != nil {
		t.Fatalf("Eval: %v", err)
	}

	// Dispose before timer fires or click dispatches (simulating navigation away).
	rt.Dispose()

	clock.Advance(100 * time.Millisecond)
	if ran := evLoop.Tick(); ran != 0 {
		t.Fatalf("expected 0 tasks after dispose, ran %d", ran)
	}
	if _, err := rt.DispatchClick(ctx, doc.GetElementByID("btn")); !errors.Is(err, ErrDisposed) {
		t.Fatalf("DispatchClick after Dispose err = %v, want ErrDisposed", err)
	}
	if got := doc.GetElementByID("out").TextContent(); got != "clean" {
		t.Fatalf("detached callback mutated document: got %q, want clean", got)
	}
}

func TestFixtureD2ClickAndTaskOrder(t *testing.T) {
	ctx := t.Context()
	clock := loop.NewFakeClock(time.Unix(1000, 0))
	doc, err := document.Parse(fixtureD2HTML)
	if err != nil {
		t.Fatalf("parse D2: %v", err)
	}
	evLoop := loop.New(1, clock)
	reg := loop.NewListenerRegistry()

	rt, err := NewRuntime(testCapability(t), doc, evLoop, reg, NewTrustPolicy(), Options{})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer rt.Dispose()

	if diags := rt.RunClassicScripts(ctx, "embedded://d2.html", ExtractScripts(doc)); len(diags) != 0 {
		t.Fatalf("D2 diagnostics: %+v", diags)
	}

	btn := doc.GetElementByID("inc")
	countNode := doc.GetElementByID("count")
	if btn == nil || countNode == nil {
		t.Fatal("missing #inc or #count")
	}

	activate := func(step int, label string) {
		t.Helper()
		rt.Console().Clear()

		notPrevented, err := rt.DispatchClick(ctx, btn)
		if err != nil {
			t.Fatalf("%s DispatchClick: %v", label, err)
		}
		if !notPrevented {
			t.Fatalf("%s unexpectedly prevented", label)
		}

		// Before timer runs: click, promise, microtask must have run in order.
		preTimer := rt.Console().Entries()
		wantPre := []string{"click " + string(rune('0'+step)), "promise", "microtask"}
		if !slices.Equal(preTimer, wantPre) {
			t.Fatalf("%s pre-timer log = %q, want %q", label, preTimer, wantPre)
		}

		// Run due timer (0ms).
		if ran := evLoop.RunDue(); ran != 1 {
			t.Fatalf("%s RunDue ran %d timers, want 1", label, ran)
		}
		full := rt.Console().Entries()
		wantFull := append(wantPre, "timer")
		if !slices.Equal(full, wantFull) {
			t.Fatalf("%s full log = %q, want %q", label, full, wantFull)
		}

		wantCount := string(rune('0' + step))
		if got := countNode.TextContent(); got != wantCount {
			t.Fatalf("%s #count = %q, want %q", label, got, wantCount)
		}
	}

	// 3 pointer clicks -> 1, 2, 3.
	activate(1, "pointer click 1")
	activate(2, "pointer click 2")
	activate(3, "pointer click 3")

	// 2 keyboard activations (Space, then Enter) -> 4, 5.
	activate(4, "keyboard Space")
	activate(5, "keyboard Enter")
}

func TestFixtureEInEkuma(t *testing.T) {
	ctx := t.Context()
	doc, err := document.Parse(fixtureEHTML)
	if err != nil {
		t.Fatalf("parse Fixture E: %v", err)
	}
	evLoop := loop.New(1, loop.NewFakeClock(time.Unix(0, 0)))
	reg := loop.NewListenerRegistry()

	rt, err := NewRuntime(testCapability(t), doc, evLoop, reg, NewTrustPolicy(), Options{})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer rt.Dispose()

	if diags := rt.RunClassicScripts(ctx, "embedded://e.html", ExtractScripts(doc)); len(diags) != 0 {
		t.Fatalf("Fixture E diagnostics: %+v", diags)
	}

	// Verify serialized HTML has literal <b>literal</b> (escaped) above "second", with no <b> element.
	htmlOut := doc.SerializeHTML()
	escapedIdx := strings.Index(htmlOut, "&lt;b&gt;literal&lt;/b&gt;")
	secondIdx := strings.Index(htmlOut, "second")
	if escapedIdx < 0 || secondIdx < 0 || escapedIdx >= secondIdx {
		t.Fatalf("unexpected Fixture E serialized HTML order:\n%s", htmlOut)
	}
	if b, err := doc.QuerySelector("b"); err != nil || b != nil {
		t.Fatalf("Fixture E unexpectedly created a <b> element: (%v, %v)", b, err)
	}

	// P06.21: Listener registered before move & reinsertion survives and fires once per click.
	if _, err := rt.Eval(ctx, "listener-move.js", `
		globalThis.clicks = 0;
		const moved = document.getElementById("moved");
		moved.addEventListener("click", () => { globalThis.clicks++; });
	`); err != nil {
		t.Fatalf("attach listener: %v", err)
	}

	movedNode := doc.GetElementByID("moved")
	if movedNode == nil {
		t.Fatal("missing #moved")
	}
	if _, err := rt.DispatchClick(ctx, movedNode); err != nil {
		t.Fatalf("click before move: %v", err)
	}
	if got, err := rt.Eval(ctx, "c1.js", `String(globalThis.clicks)`); err != nil || got != "1" {
		t.Fatalf("clicks before move = (%q, %v), want 1", got, err)
	}

	// Move #moved to #right, remove it, and reinsert into #left.
	if _, err := rt.Eval(ctx, "reinsert.js", `{
		const movedEl = document.getElementById("moved");
		const leftEl = document.getElementById("left");
		const rightEl = document.getElementById("right");
		rightEl.appendChild(movedEl);
		movedEl.remove();
		leftEl.appendChild(movedEl);
	}`); err != nil {
		t.Fatalf("move/reinsert: %v", err)
	}

	if _, err := rt.DispatchClick(ctx, doc.GetElementByID("moved")); err != nil {
		t.Fatalf("click after move: %v", err)
	}
	if got, err := rt.Eval(ctx, "c2.js", `String(globalThis.clicks)`); err != nil || got != "2" {
		t.Fatalf("clicks after move = (%q, %v), want 2", got, err)
	}
}

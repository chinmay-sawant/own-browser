package render

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/chinmay-sawant/blinkless/css"
	blinkhtml "github.com/chinmay-sawant/blinkless/html"
	"github.com/chinmay-sawant/blinkless/layout"
	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/ownframe"
)

func newLive(t *testing.T, source string) *LiveView {
	t.Helper()
	doc, err := document.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	page, err := New(t.Context(), "<body></body>")
	if err != nil {
		t.Fatal(err)
	}
	v := NewLiveView(page, doc, nil)
	checkSync(t, v, PatchRebuilt)
	return v
}

func checkSync(t *testing.T, v *LiveView, want PatchOutcome) {
	t.Helper()
	if got, err := v.Sync(t.Context()); err != nil || got != want {
		t.Fatalf("sync revision %d = %v, %v, want %v", v.doc.Revision(), got, err, want)
	}
}

func mustLiveBox(t *testing.T, v *LiveView, n *document.Node) ownframe.Box {
	t.Helper()
	b, ok := v.Box(n)
	if !ok || v.Target(b) != n {
		t.Fatalf("no matching box for %v %s %q", n.Key(), n.Tag(), n.TextContent())
	}
	return b
}

// TestBlinklessLiveDOMBoundary exercises the public snapshot adapter surface.
// Find exposes the first match as a value, with no node or children. Direct
// text runs in a span have paint but may not have individual hit boxes.
func TestBlinklessLiveDOMBoundary(t *testing.T) {
	doc, err := blinkhtml.Parse([]byte(fixtureEHTML))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := doc.Find("same"); !ok || got.Text != "first" {
		t.Fatalf("Find(same)=%v, %v", got, ok)
	}
	styled, err := css.Apply(t.Context(), doc, css.Options{WidthPx: 960, HeightPx: 640})
	if err != nil {
		t.Fatal(err)
	}
	display, err := layout.DisplayList(t.Context(), styled)
	if err != nil {
		t.Fatal(err)
	}
	defer display.Release()
	var spans, text int
	for _, box := range display.Boxes {
		if box.ID == "same" {
			spans++
		}
	}
	for _, op := range display.Ops {
		if op.Kind == layout.DisplayOpText {
			text++
		}
	}
	t.Logf("Blinkless raw E: %d text operations, %d #same hit boxes", text, spans)
	if text != 2 {
		t.Fatalf("unexpected E text count %d", text)
	}
}

func TestLiveViewPatchBatch(t *testing.T) {
	v := newLive(t, fixtureD1HTML+`<p id="other" style="width:160px;height:32px">One</p><script>throw Error("inert")</script>`)
	if strings.Contains(v.Source(), "script") || strings.Contains(v.doc.SerializeHTML(), "data-action=") {
		t.Fatal("render annotations or scripts leaked")
	}
	s := v.doc.GetElementByID("state")
	s.SetTextContent("intermediate")
	s.SetTextContent("Ready")
	v.doc.GetElementByID("other").SetTextContent("Two")
	gen := v.page.Probe().Generation()
	checkSync(t, v, PatchApplied)
	checkSync(t, v, 0)
	if got := v.page.Probe().Generation(); got != gen+1 {
		t.Fatalf("expected one presentation, generation %d -> %d", gen, got)
	}
	if got := paintedLines(t, v.page); !slices.Equal(got, []string{"Ready", "Two"}) {
		t.Fatalf("painted=%q", got)
	}
	compareLive(t, v)
	v.page.SetSize(480, 640)
	if err := v.page.Redraw(t.Context()); err != nil {
		t.Fatal(err)
	}
	compareLive(t, v)
}

func TestLiveViewPatchFallback(t *testing.T) {
	v := newLive(t, `<!doctype html><style>#s{display:inline;font-family:sans-serif}</style><div id="d" style="width:200px"><span id="s">abc</span></div>`)
	const text = "a much longer text that resizes the span"
	v.doc.GetElementByID("s").SetTextContent(text)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := v.Sync(ctx); err == nil || strings.Contains(v.Source(), text) {
		t.Fatal("cancelled paint committed")
	}
	checkSync(t, v, PatchRebuilt)
	compareLive(t, v)
	t.Logf("refusal recovery revision=%d paint=%+v", v.doc.Revision(), textOps(t, v.page))
}

func TestLiveViewIdentity(t *testing.T) {
	v := newLive(t, fixtureEHTML)
	left := v.doc.GetElementByID("left")
	right := v.doc.GetElementByID("right")
	first := v.doc.GetElementByID("same")
	second := right.FirstChild()
	var clicked *document.Node
	v.page.Handle(ownframe.Handlers{Click: func(ctx context.Context, b ownframe.Box) error { clicked = v.Target(b); return nil }})
	click := func(b ownframe.Box) *document.Node {
		t.Helper()
		clicked = nil
		if err := v.page.Click(t.Context(), b.X+b.W/2, b.Y+b.H/2); err != nil {
			t.Fatal(err)
		}
		return clicked
	}
	row := func(label string, want *document.Node) {
		t.Helper()
		got := v.doc.GetElementByID("same")
		if got != want {
			t.Fatalf("%s: lookup %v want %v", label, got.Key(), want.Key())
		}
		t.Logf("%s A=%v B=%v left=%q right=%q same=%v ops=%+v", label, first.Key(), second.Key(), left.TextContent(), right.TextContent(), got.Key(), textOps(t, v.page))
		compareLive(t, v)
		raw, err := New(t.Context(), v.doc.SerializeHTML())
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(v.page.Probe().PNG(), raw.Probe().PNG()) {
			t.Fatalf("%s: hit annotations changed E pixels", label)
		}
	}
	row("parse", first)
	old := mustLiveBox(t, v, first)
	if click(old) != first {
		t.Fatal("missing initial hit")
	}
	if _, err := right.AppendChild(first); err != nil {
		t.Fatal(err)
	}
	checkSync(t, v, PatchRebuilt)
	row("move", second)
	if click(old) == first || click(mustLiveBox(t, v, first)) != first || click(mustLiveBox(t, v, second)) != second {
		t.Fatal("moved hit or sibling mismatch")
	}
	first.Remove()
	checkSync(t, v, PatchRebuilt)
	row("remove", second)
	if _, ok := v.Box(first); ok || v.Target(old) != nil {
		t.Fatal("detached node remains a hit target")
	}
	first.SetID("moved")
	first.SetTextContent("<b>literal</b>")
	if _, err := left.AppendChild(first); err != nil {
		t.Fatal(err)
	}
	checkSync(t, v, PatchRebuilt)
	row("rename/reinsert", second)
	if click(mustLiveBox(t, v, first)) != first {
		t.Fatal("lost reinserted hit")
	}
	other := newLive(t, fixtureEHTML)
	if other.Target(old) != nil {
		t.Fatal("hit leaked across documents")
	}
}

func TestLiveViewControls(t *testing.T) {
	v := newLive(t, `<button id="inc">Add</button><input><input id="dup"><input id="dup"><div><span data-action="win-close">anon</span></div>`)
	nodes, _ := v.doc.QuerySelectorAll("input")
	nodes = append(nodes, v.doc.GetElementByID("inc"))
	for _, n := range nodes {
		b := mustLiveBox(t, v, n)
		if b.ID == "" || v.ByID(b.ID) != n {
			t.Fatalf("failed control mapping %v -> %s", n.Key(), b.ID)
		}
		if err := v.page.Form().Focus(t.Context(), b.ID); err != nil || v.page.Form().FocusID() != b.ID {
			t.Fatalf("failed focus for %q: %v", b.ID, err)
		}
	}
	anon, _ := v.doc.QuerySelector("span")
	if b := mustLiveBox(t, v, anon); b.Action == "win-close" {
		t.Fatal("reserved action leaked")
	}
	accessible := func() bool {
		tree, err := v.page.Access().AccessibilityTree()
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(tree.Nodes, func(n ownframe.AccessibilityNode) bool {
			return n.ElementID == "inc" && n.Role == ownframe.AccessibilityButton
		})
	}
	if !accessible() {
		t.Fatal("no accessible button before removal")
	}
	v.doc.GetElementByID("inc").Remove()
	checkSync(t, v, PatchRebuilt)
	if accessible() || v.page.Form().FocusID() == "inc" || v.ByID("inc") != nil {
		t.Fatal("removed button retained focus")
	}
}

func TestLiveViewSubtreeReplacement(t *testing.T) {
	v := newLive(t, `<div id="parent"><span id="child">visible</span></div><p id="other">sibling</p>`)
	child := v.doc.GetElementByID("child")
	old := mustLiveBox(t, v, child)
	parent := child.Parent()
	if err := parent.SetInnerHTML(`<b>replacement</b><script>throw Error()</script>`); err != nil {
		t.Fatal(err)
	}
	v.doc.GetElementByID("other").SetTextContent("updated")
	checkSync(t, v, PatchRebuilt)
	if child.TextContent() != "visible" || v.Target(old) != nil || strings.Contains(v.Source(), "throw") {
		t.Fatal("stale hit, lost reference or leaked inserted script")
	}
	compareLive(t, v)
	parent.SetTextContent("")
	checkSync(t, v, PatchRebuilt)
	if got := paintedLines(t, v.page); !slices.Equal(got, []string{"updated"}) {
		t.Fatalf("stale paint %q", got)
	}
	compareLive(t, v)
}

func TestLiveViewStyle(t *testing.T) {
	v := newLive(t, `<div id="outer"><span>hello</span></div><p id="peer" style="color:blue;width:100px;height:32px">world</p>`)
	inner, _ := v.doc.QuerySelector("span")
	peer := v.doc.GetElementByID("peer")
	v.doc.GetElementByID("outer").Style().SetProperty("color", "red")
	checkSync(t, v, PatchRebuilt)
	got, other := v.Style(inner), v.Style(peer)
	if got["color"] != "rgb(255, 0, 0)" || other["color"] != "rgb(0, 0, 255)" || other["width"] != "100px" || other["height"] != "32px" {
		t.Fatalf("styles=%v, %v", got, other)
	}
}

func TestLiveViewReplay(t *testing.T) {
	const seed = 43
	rng := rand.New(rand.NewPCG(0, seed))
	v := newLive(t, `<div id="wrap" style="width:180px"><p id="state">initial</p><p>trailing text</p></div>`)
	wrap := v.doc.GetElementByID("wrap")
	state := v.doc.GetElementByID("state")
	for i := range 18 {
		switch rng.IntN(3) {
		case 0:
			node := v.doc.CreateElement("p")
			node.SetTextContent(fmt.Sprintf("insert %d", i))
			if _, err := wrap.InsertBefore(node, state); err != nil {
				t.Fatal(err)
			}
		case 1:
			state.SetTextContent(strings.Repeat("wrap ", 1+rng.IntN(15)))
		case 2:
			if n := state.PrevSibling(); n != nil {
				n.Remove()
			}
		}
		out, err := v.Sync(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("seed=%d step=%d revision=%d outcome=%v", seed, i, v.doc.Revision(), out)
		compareLive(t, v)
	}
}

func compareLive(t *testing.T, v *LiveView) {
	t.Helper()
	w, h := v.page.Size()
	ref, err := NewSize(t.Context(), v.Source(), w, h)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := textOps(t, v.page), textOps(t, ref); !slices.Equal(got, want) {
		t.Fatalf("text ops %+v, reference %+v", got, want)
	}
	if got, want := v.page.Boxes(), ref.Boxes(); !slices.EqualFunc(got, want, func(a, b ownframe.Box) bool {
		return a.Action == b.Action && a.ID == b.ID && a.X == b.X && a.Y == b.Y && a.W == b.W && a.H == b.H
	}) {
		t.Fatalf("boxes differ from full layout")
	}
	if got, want := v.page.Probe().PNG(), ref.Probe().PNG(); len(got) == 0 || !bytes.Equal(got, want) {
		t.Fatal("pixels differ from full render")
	}
}

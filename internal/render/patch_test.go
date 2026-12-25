package render

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/ownframe"
)

const fixtureD1HTML = `<!doctype html><p id="state" style="width:160px;height:32px">Waiting</p>`

const fixtureEHTML = `<!doctype html>
<div id="left"><span id="same">first</span></div>
<div id="right"><span id="same">second</span></div>`

func TestPatchFallback(t *testing.T) {
	t.Run("fixed-size PatchElement succeeds", func(t *testing.T) {
		ctx := t.Context()
		doc, err := document.Parse(fixtureD1HTML)
		if err != nil {
			t.Fatal(err)
		}
		page, err := New(ctx, doc.SerializeHTML())
		if err != nil {
			t.Fatal(err)
		}
		if got := paintedLines(t, page); !slices.Equal(got, []string{"Waiting"}) {
			t.Fatalf("initial painted = %q, want [Waiting]", got)
		}

		state := doc.GetElementByID("state")
		if state == nil {
			t.Fatal("missing #state element")
		}
		state.SetTextContent("Ready")

		rebuildCount := 0
		patcher := &TextPatcher{
			Page: page,
			Rebuild: func(ctx context.Context) error {
				rebuildCount++
				return SyncDocument(ctx, page, doc)
			},
		}

		outcome, err := patcher.ApplyText(ctx, "state", "Ready")
		if err != nil {
			t.Fatalf("ApplyText: %v", err)
		}
		if outcome != PatchApplied {
			t.Fatalf("outcome = %v, want %v", outcome, PatchApplied)
		}
		if rebuildCount != 0 {
			t.Fatalf("rebuildCount = %d, want 0", rebuildCount)
		}
		if got := paintedLines(t, page); !slices.Equal(got, []string{"Ready"}) {
			t.Fatalf("painted after patch = %q, want [Ready]", got)
		}

		page.SetSize(480, 640)
		if err := page.Redraw(ctx); err != nil {
			t.Fatalf("Redraw after resize: %v", err)
		}
		if got := paintedLines(t, page); !slices.Equal(got, []string{"Ready"}) {
			t.Fatalf("painted after resize = %q, want [Ready]", got)
		}
	})

	t.Run("injected refusal falls back to SyncDocument once", func(t *testing.T) {
		ctx := t.Context()
		doc, err := document.Parse(fixtureD1HTML)
		if err != nil {
			t.Fatal(err)
		}
		page, err := New(ctx, doc.SerializeHTML())
		if err != nil {
			t.Fatal(err)
		}

		state := doc.GetElementByID("state")
		state.SetTextContent("Ready")

		rebuildCount := 0
		patcher := &TextPatcher{
			Page: page,
			PatchFn: func(context.Context, string, ownframe.ElementEdit) error {
				return fmt.Errorf("injected: %w", ErrPatchRefused)
			},
			Rebuild: func(ctx context.Context) error {
				rebuildCount++
				return SyncDocument(ctx, page, doc)
			},
		}

		outcome, err := patcher.ApplyText(ctx, "state", "Ready")
		if err != nil {
			t.Fatalf("ApplyText: %v", err)
		}
		if outcome != PatchRebuilt {
			t.Fatalf("outcome = %v, want %v", outcome, PatchRebuilt)
		}
		if rebuildCount != 1 {
			t.Fatalf("rebuildCount = %d, want 1", rebuildCount)
		}
		if got := paintedLines(t, page); !slices.Equal(got, []string{"Ready"}) {
			t.Fatalf("painted after rebuild = %q, want [Ready]", got)
		}

		page.SetSize(480, 640)
		if err := page.Redraw(ctx); err != nil {
			t.Fatalf("Redraw after resize: %v", err)
		}
		if got := paintedLines(t, page); !slices.Equal(got, []string{"Ready"}) {
			t.Fatalf("painted after resize = %q, want [Ready]", got)
		}
	})

	t.Run("real refused layout falls back cleanly", func(t *testing.T) {
		ctx := t.Context()
		const resizeRefusalHTML = `<!doctype html><style>#s{font-family:sans-serif}</style><div id="d" style="width:200px"><span id="s">abc</span></div>`
		doc, err := document.Parse(resizeRefusalHTML)
		if err != nil {
			t.Fatal(err)
		}
		page, err := New(ctx, doc.SerializeHTML())
		if err != nil {
			t.Fatal(err)
		}

		const longText = "a much longer text that resizes the span"
		span := doc.GetElementByID("s")
		if span == nil {
			t.Fatal("missing #s element")
		}
		span.SetTextContent(longText)

		rebuildCount := 0
		patcher := &TextPatcher{
			Page: page,
			Rebuild: func(ctx context.Context) error {
				rebuildCount++
				return SyncDocument(ctx, page, doc)
			},
		}

		outcome, err := patcher.ApplyText(ctx, "s", longText)
		if err != nil {
			t.Fatalf("ApplyText: %v", err)
		}
		if outcome != PatchRebuilt {
			t.Fatalf("outcome = %v, want %v (expected real OwnFrame refusal on inline span resize)", outcome, PatchRebuilt)
		}
		if rebuildCount != 1 {
			t.Fatalf("rebuildCount = %d, want 1", rebuildCount)
		}
		if got := paintedTextJoined(t, page); got != longText {
			t.Fatalf("painted text = %q, want %q", got, longText)
		}

		page.SetSize(480, 640)
		if err := page.Redraw(ctx); err != nil {
			t.Fatalf("Redraw after resize: %v", err)
		}
		if got := paintedTextJoined(t, page); got != longText {
			t.Fatalf("painted text after resize = %q, want %q", got, longText)
		}
	})

	t.Run("empty string clears children and markup is escaped", func(t *testing.T) {
		ctx := t.Context()
		const nestedHTML = `<!doctype html><p id="state" style="width:160px;height:32px"><span>Waiting</span></p>`
		doc, err := document.Parse(nestedHTML)
		if err != nil {
			t.Fatal(err)
		}
		page, err := New(ctx, doc.SerializeHTML())
		if err != nil {
			t.Fatal(err)
		}
		if got := paintedLines(t, page); !slices.Equal(got, []string{"Waiting"}) {
			t.Fatalf("initial painted = %q, want [Waiting]", got)
		}

		state := doc.GetElementByID("state")
		patcher := &TextPatcher{
			Page: page,
			Rebuild: func(ctx context.Context) error {
				return SyncDocument(ctx, page, doc)
			},
		}

		// Clear children with empty string.
		state.SetTextContent("")
		if _, err := patcher.ApplyText(ctx, "state", ""); err != nil {
			t.Fatalf("ApplyText empty: %v", err)
		}
		if got := paintedLines(t, page); len(got) != 0 {
			t.Fatalf("painted after empty string = %q, want empty", got)
		}

		// Write literal markup and verify no bold child is created and literal text paints.
		const literalMarkup = "<b>Ready</b>"
		state.SetTextContent(literalMarkup)
		if _, err := patcher.ApplyText(ctx, "state", literalMarkup); err != nil {
			t.Fatalf("ApplyText literal markup: %v", err)
		}
		if got := paintedLines(t, page); !slices.Equal(got, []string{literalMarkup}) {
			t.Fatalf("painted after literal markup = %q, want [%s]", got, literalMarkup)
		}
		if b, err := state.QuerySelector("b"); err != nil || b != nil {
			t.Fatalf("expected no <b> child element in authoritative doc, got %v (err=%v)", b, err)
		}

		// Force a full rebuild from serialized HTML and confirm markup stays escaped.
		if err := SyncDocument(ctx, page, doc); err != nil {
			t.Fatalf("SyncDocument: %v", err)
		}
		if got := paintedLines(t, page); !slices.Equal(got, []string{literalMarkup}) {
			t.Fatalf("painted after SyncDocument = %q, want [%s]", got, literalMarkup)
		}
	})
}

func TestApplyPatches(t *testing.T) {
	ctx := t.Context()
	doc, err := document.Parse(`<!doctype html><p id="a" style="width:160px;height:32px">One</p><p id="b" style="width:160px;height:32px">Two</p>`)
	if err != nil {
		t.Fatal(err)
	}
	page, err := New(ctx, doc.SerializeHTML())
	if err != nil {
		t.Fatal(err)
	}

	nextA, nextB := "Alpha", "Beta"
	doc.GetElementByID("a").SetTextContent(nextA)
	doc.GetElementByID("b").SetTextContent(nextB)

	rebuilds := 0
	rebuild := func(ctx context.Context) error {
		rebuilds++
		return SyncDocument(ctx, page, doc)
	}

	outcome, err := ApplyPatches(ctx, page, []ownframe.ElementPatch{
		{ID: "a", Edits: []ownframe.ElementEdit{{Text: &nextA}}},
		{ID: "b", Edits: []ownframe.ElementEdit{{Text: &nextB}}},
	}, rebuild)
	if err != nil {
		t.Fatalf("ApplyPatches: %v", err)
	}
	if outcome != PatchApplied || rebuilds != 0 {
		t.Fatalf("outcome=%v rebuilds=%d, want PatchApplied and 0", outcome, rebuilds)
	}
	if got := paintedLines(t, page); !slices.Equal(got, []string{"Alpha", "Beta"}) {
		t.Fatalf("painted = %q, want [Alpha Beta]", got)
	}

	// Patching a missing element ID triggers OwnFrame refusal and rebuild fallback.
	gamma := "Gamma"
	doc.GetElementByID("a").SetTextContent(gamma)
	outcome, err = ApplyPatches(ctx, page, []ownframe.ElementPatch{
		{ID: "missing", Edits: []ownframe.ElementEdit{{Text: &gamma}}},
	}, rebuild)
	if err != nil {
		t.Fatalf("ApplyPatches refusal: %v", err)
	}
	if outcome != PatchRebuilt || rebuilds != 1 {
		t.Fatalf("outcome=%v rebuilds=%d, want PatchRebuilt and 1", outcome, rebuilds)
	}
	if got := paintedLines(t, page); !slices.Equal(got, []string{"Gamma", "Beta"}) {
		t.Fatalf("painted after batch rebuild = %q, want [Gamma Beta]", got)
	}
}

func TestFixtureERenderEquivalence(t *testing.T) {
	ctx := t.Context()
	doc, err := document.Parse(fixtureEHTML)
	if err != nil {
		t.Fatal(err)
	}

	page, err := New(ctx, doc.SerializeHTML())
	if err != nil {
		t.Fatal(err)
	}

	// Execute Fixture E's exact DOM mutations.
	left := doc.GetElementByID("left")
	right := doc.GetElementByID("right")
	first := doc.GetElementByID("same")
	if left == nil || right == nil || first == nil {
		t.Fatalf("missing fixture E nodes: left=%v right=%v first=%v", left, right, first)
	}
	if _, err := right.AppendChild(first); err != nil {
		t.Fatalf("right.AppendChild(first): %v", err)
	}
	first.Remove()
	first.SetAttribute("id", "moved")
	first.SetTextContent("<b>literal</b>")
	if _, err := left.AppendChild(first); err != nil {
		t.Fatalf("left.AppendChild(first): %v", err)
	}

	// Synchronize the existing page from the authoritative document.
	if err := SyncDocument(ctx, page, doc); err != nil {
		t.Fatalf("SyncDocument: %v", err)
	}

	// Build a fresh reference render from the serialized HTML at 960x640.
	ref, err := NewSize(ctx, doc.SerializeHTML(), 960, 640)
	if err != nil {
		t.Fatalf("NewSize reference: %v", err)
	}

	assertFixtureEFrame(t, page, ref, "initial 960x640")

	// Resize to 480x640 and verify literal order and equivalence.
	page.SetSize(480, 640)
	if err := page.Redraw(ctx); err != nil {
		t.Fatalf("Redraw 480x640: %v", err)
	}
	refNarrow, err := NewSize(ctx, doc.SerializeHTML(), 480, 640)
	if err != nil {
		t.Fatalf("NewSize 480x640 reference: %v", err)
	}
	assertFixtureEFrame(t, page, refNarrow, "resized 480x640")

	// Resize back to 960x640 and verify byte-for-byte equivalence with original reference.
	page.SetSize(960, 640)
	if err := page.Redraw(ctx); err != nil {
		t.Fatalf("Redraw 960x640: %v", err)
	}
	assertFixtureEFrame(t, page, ref, "restored 960x640")
}

func assertFixtureEFrame(t *testing.T, gotPage, wantPage *ownframe.Page, label string) {
	t.Helper()

	wantLines := []string{"<b>literal</b>", "second"}
	gotLines := paintedLines(t, gotPage)
	if !slices.Equal(gotLines, wantLines) {
		t.Fatalf("%s: painted lines = %q, want %q", label, gotLines, wantLines)
	}

	gotOps := textOps(t, gotPage)
	wantOps := textOps(t, wantPage)
	if !slices.Equal(gotOps, wantOps) {
		t.Fatalf("%s: text display ops differ:\ngot:  %+v\nwant: %+v", label, gotOps, wantOps)
	}
	if len(gotOps) < 2 || gotOps[0].y >= gotOps[len(gotOps)-1].y {
		t.Fatalf("%s: expected <b>literal</b> above second, ops=%+v", label, gotOps)
	}

	gotPNG := gotPage.Probe().PNG()
	wantPNG := wantPage.Probe().PNG()
	if len(gotPNG) == 0 || len(wantPNG) == 0 {
		t.Fatalf("%s: expected non-empty PNG bytes (got=%d, want=%d)", label, len(gotPNG), len(wantPNG))
	}
	if !bytes.Equal(gotPNG, wantPNG) {
		t.Fatalf("%s: PNG bytes differ (got %d bytes, want %d bytes)", label, len(gotPNG), len(wantPNG))
	}
}

type textOpSummary struct {
	text string
	x, y float64
	w, h float64
}

func textOps(t *testing.T, page *ownframe.Page) []textOpSummary {
	t.Helper()
	display := page.Probe().Display()
	if display == nil {
		t.Fatal("expected vector display")
	}
	var out []textOpSummary
	for _, op := range display.Ops {
		if op.Kind != ownframe.DisplayOpText {
			continue
		}
		out = append(out, textOpSummary{
			text: op.Text,
			x:    op.X,
			y:    op.Y,
			w:    op.W,
			h:    op.H,
		})
	}
	return out
}

func paintedTextJoined(t *testing.T, page *ownframe.Page) string {
	t.Helper()
	lines := paintedLines(t, page)
	var out string
	for i, line := range lines {
		if i > 0 {
			out += " "
		}
		out += line
	}
	return out
}

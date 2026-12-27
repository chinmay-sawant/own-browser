package render

import (
	"image"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/chinmay-sawant/ownframe"
)

func TestLiteralDocument(t *testing.T) {
	const token = "{{.Title}}"
	page, err := New(t.Context(), "<p>"+token+"</p>")
	if err != nil {
		t.Fatal(err)
	}
	if got := paintedLines(t, page); !slices.Equal(got, []string{token}) {
		t.Fatalf("painted %q, want %q", got, token)
	}
}

func TestLiteralReload(t *testing.T) {
	page, err := New(t.Context(), "<p>{{.First}}</p>")
	if err != nil {
		t.Fatal(err)
	}
	if err := Load(t.Context(), page, "<p>{{.Second}}</p>"); err != nil {
		t.Fatal(err)
	}
	if got := paintedLines(t, page); !slices.Equal(got, []string{"{{.Second}}"}) {
		t.Fatalf("painted %q after load, want only {{.Second}}", got)
	}
}

func TestResizeRoundTrip(t *testing.T) {
	source, err := os.ReadFile("../../testdata/site/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page, err := New(t.Context(), string(source))
	if err != nil {
		t.Fatal(err)
	}
	wide := readCard(t, page)
	original := slices.Clone(wide.lines)
	resize := func(width int) cardView {
		t.Helper()
		page.SetSize(width, 640)
		if err := page.Redraw(t.Context()); err != nil {
			t.Fatal(err)
		}
		return readCard(t, page)
	}

	narrow := resize(480)
	if !slices.Equal(original, wide.lines) {
		t.Fatal("resizing changed the previous frame's text summary")
	}
	if len(wide.lines) != 4 || len(narrow.lines) <= len(wide.lines) {
		t.Fatalf("expected a single paragraph line to wrap: wide %q, narrow %q", wide.lines, narrow.lines)
	}
	if narrow.card.Dy() <= wide.card.Dy() || narrow.chapter.Min.Y <= wide.chapter.Min.Y {
		t.Fatalf("wrapped text did not move the card bottom and chapter link: wide %+v, narrow %+v", wide, narrow)
	}

	restored := resize(960)
	if restored.card != wide.card || restored.chapter != wide.chapter || !slices.Equal(original, restored.lines) {
		t.Fatalf("layout changed after round trip: initial %+v, restored %+v", wide, restored)
	}
}

// Copy just the values needed for comparison. The page may reuse its display on redraw.
func paintedLines(t *testing.T, page *ownframe.Page) []string {
	t.Helper()
	display := page.Probe().Display()
	if display == nil {
		t.Fatal("expected vector display")
	}
	lines := []string{}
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

type cardView struct {
	lines   []string
	card    image.Rectangle
	chapter image.Rectangle
}

func readCard(t *testing.T, page *ownframe.Page) cardView {
	t.Helper()
	view := cardView{lines: paintedLines(t, page)}
	const paragraph = "Keep {{.Title}} exactly as written when this line wraps on a narrow screen."
	n := len(view.lines)
	if n < 4 {
		t.Fatalf("missing reader lines: %q", view.lines)
	}
	if got := strings.Join(view.lines[1:n-2], " "); got != paragraph {
		t.Fatalf("painted paragraph %q, want %q", got, paragraph)
	}
	if view.lines[0] != "A small reader" || view.lines[n-2] != "Read chapter two" || view.lines[n-1] != "Return to heading" {
		t.Fatalf("unexpected heading or link order: %q", view.lines)
	}

	display := page.Probe().Display()
	if display.PointsPerPixel <= 0 {
		t.Fatalf("invalid display scale %g", display.PointsPerPixel)
	}
	px := func(pt float64) int { return int(math.Round(pt / display.PointsPerPixel)) }
	var bottom image.Rectangle
	for _, op := range display.Ops {
		rect := image.Rect(px(op.X), px(op.Y), px(op.X+op.W), px(op.Y+op.H))
		switch op.LinkURI() {
		case "next.html":
			view.chapter = rect
		case "#heading":
			bottom = rect
		}
		if op.Kind == ownframe.DisplayOpFillRect && op.Alpha == 1 {
			rgb := [3]float64{math.Round(op.R * 255), math.Round(op.G * 255), math.Round(op.B * 255)}
			if rgb == [3]float64{0xdc, 0xec, 0xff} {
				view.card = rect
			}
		}
	}

	width, height := page.Size()
	if view.card.Empty() || view.card.Min != image.Pt(24, 24) || view.card.Max.X != width-24 {
		t.Fatalf("expected #dcecff card within 24px margins at width %d, got %v", width, view.card)
	}
	heading, hasHeading := page.BoxByID("heading")
	literal, hasLiteral := page.BoxByID("literal")
	if !hasHeading || !hasLiteral || heading.Y+heading.H > literal.Y {
		t.Fatal("heading and paragraph missing or overlapping")
	}
	if view.chapter.Empty() || !view.chapter.In(view.card) || float64(view.chapter.Min.Y) < literal.Y+literal.H {
		t.Fatalf("chapter link %v must follow paragraph inside card %v", view.chapter, view.card)
	}
	if bottom.Empty() || bottom.Min.Y < height {
		t.Fatalf("return link %v should begin below the viewport", bottom)
	}
	t.Logf("%dx%d card=%v paragraph lines=%d chapter=%v return=%v", width, height, view.card, n-3, view.chapter, bottom)
	return view
}

func TestReaderColorScheme(t *testing.T) {
	page, err := New(t.Context(), `<html><head><style>html { color-scheme: light dark; background: light-dark(#eee,#222) }</style></head><body><p>Contrast</p></body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range page.Probe().Display().Ops {
		if op.Kind == ownframe.DisplayOpText && op.Text == "Contrast" {
			if op.R > .3 || op.G > .3 || op.B > .3 {
				t.Fatalf("expected dark text on light background, got %.2f,%.2f,%.2f", op.R, op.G, op.B)
			}
			return
		}
	}
	t.Fatal("missing paragraph")
}

func TestWikipediaReplayableNoBitmapFallback(t *testing.T) {
	// Reproduces both exact Wikipedia conditions that previously forced OwnFrame
	// onto its software bitmap fallback and crashed with:
	//   ownframe: bitmap: canvas exceeds 67108864 pixels
	// 1. Portable_Network_Graphics infobox checkerboard: background-attachment: fixed
	// 2. Vector 2022 header icons: mask-image: url("data:image/svg+xml,...") with z-index: 3
	// Combined with a >64MP document height (1280 * 60000 = 76,800,000 > 67,108,864).
	doc := `<!doctype html><html><head><style>
.vector-icon {
  position: relative;
  z-index: 3;
  width: 18px;
  height: 18px;
  background-color: #202122;
  -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='20' height='20'%3E%3Ccircle cx='10' cy='10' r='8'/%3E%3C/svg%3E");
  mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='20' height='20'%3E%3Ccircle cx='10' cy='10' r='8'/%3E%3C/svg%3E");
}
.tall-article { height: 60000px; }
</style></head><body>
<span class="vector-icon"></span>
<div style="background-color: #fff;
background-image: linear-gradient(45deg, #eee 25%, transparent 25%, transparent 75%, #eee 75%, #eee);
background-size: 20px 20px;
background-attachment: fixed;
width: 280px; height: 210px;">PNG checkerboard</div>
<div class="tall-article"><p>Portable Network Graphics</p></div>
</body></html>`

	page, err := NewSize(t.Context(), doc, 1280, 720)
	if err != nil {
		t.Fatalf("NewSize failed (expected vector display list, not bitmap limit error): %v", err)
	}
	if page.Probe().Display() == nil {
		t.Fatal("expected non-nil vector Display(), got nil (fell back to bitmap)")
	}
	if page.Probe().Image() != nil {
		t.Fatal("expected nil fallback Image() on vector display-list path")
	}
}

func TestStrictReplayFallbackOnTallDropShadow(t *testing.T) {
	// A >64MP page with an unreplayable drop-shadow filter would fail bitmap.Paint
	// with "bitmap: canvas exceeds 67108864 pixels". NewSizeWithOptions must recover
	// via StrictReplayTheme onto the vector display-list path.
	doc := `<!doctype html><html><head><style>
.shadow { filter: drop-shadow(2px 2px 4px black); width: 200px; height: 60000px; background: #eee; }
</style></head><body><div class="shadow">Tall content</div></body></html>`

	page, err := NewSize(t.Context(), doc, 1280, 720)
	if err != nil {
		t.Fatalf("NewSize failed to recover from oversized bitmap fallback: %v", err)
	}
	if page.Probe().Display() == nil && page.Probe().Image() == nil {
		t.Fatal("expected either vector Display() or viewport-clipped Image() after tall drop-shadow load")
	}
	if img := page.Probe().Image(); img != nil {
		b := img.Bounds()
		if b.Dx()*b.Dy() > 67108864 {
			t.Fatalf("viewport bitmap exceeded 64MP cap: %dx%d", b.Dx(), b.Dy())
		}
	}
}

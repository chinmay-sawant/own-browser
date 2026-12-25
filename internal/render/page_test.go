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

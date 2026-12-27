package render

import (
	"math"
	"strings"
	"testing"

	"github.com/chinmay-sawant/ownframe"
)

func TestBgcolorPresentationalMapping(t *testing.T) {
	doc := `<!doctype html><html><head><style>
td.override { background-color: #0000ff; }
</style></head><body>
<table id="hnmain" width="85%" bgcolor="#f6f6ef">
  <tr><td bgcolor="#ff6600">Header</td></tr>
  <tr><td bgcolor="00aa00">Bare hex</td></tr>
  <tr><td class="override" bgcolor="#ff6600">Author wins</td></tr>
</table>
</body></html>`

	page, err := NewSize(t.Context(), doc, 960, 400)
	if err != nil {
		t.Fatalf("NewSize: %v", err)
	}
	d := page.Probe().Display()
	if d == nil {
		t.Fatal("expected vector display")
	}

	var sawBeige, sawOrange, sawGreen, sawBlue bool
	for _, op := range d.Ops {
		if op.Kind != ownframe.DisplayOpFillRect {
			continue
		}
		rgb := [3]int{
			int(math.Round(op.R * 255)),
			int(math.Round(op.G * 255)),
			int(math.Round(op.B * 255)),
		}
		switch rgb {
		case [3]int{0xf6, 0xf6, 0xef}:
			sawBeige = true
		case [3]int{0xff, 0x66, 0x00}:
			sawOrange = true
		case [3]int{0x00, 0xaa, 0x00}:
			sawGreen = true
		case [3]int{0x00, 0x00, 0xff}:
			sawBlue = true
		}
	}
	if !sawBeige || !sawOrange || !sawGreen {
		t.Fatalf("missing bgcolor fills: beige=%v orange=%v green=%v", sawBeige, sawOrange, sawGreen)
	}
	if !sawBlue {
		t.Fatal("author CSS rule did not override presentational bgcolor")
	}
}

func TestNormalizeLegacyColorValidation(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"#ff6600", "#ff6600", true},
		{"#f6f6ef", "#f6f6ef", true},
		{"#abc", "#abc", true},
		{"f6f6ef", "#f6f6ef", true},
		{"white", "white", true},
		{" beige ", "beige", true},
		{"", "", false},
		{"#ff6600;background:red", "", false},
		{`red" onclick="x`, "", false},
		{"url(javascript:alert(1))", "", false},
		{"#12345", "", false},
	}
	for _, tc := range cases {
		got, ok := normalizeLegacyColor(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("normalizeLegacyColor(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestVisitedNeutralizationPreservesLinkColors(t *testing.T) {
	// Mirrors Hacker News news.css where a:visited and a comma-separated
	// selector list would otherwise clobber a:link because Blinkless matches
	// :visited on every <a href>.
	doc := `<!doctype html><html><head><style>
body { color: #828282; }
a:link { color: #000000; text-decoration: none; }
a:visited { color: #828282; text-decoration: none; }
.subtext a:link, .subtext a:visited { color: #828282; }
.hnmore a:link, a:visited { color: #828282; }
</style></head><body>
<p><a href="https://example.com/story">Story Title</a></p>
<p class="subtext"><a href="https://example.com/comments">42 comments</a></p>
<p>Literal a:visited text stays intact</p>
</body></html>`

	page, err := NewSize(t.Context(), doc, 640, 320)
	if err != nil {
		t.Fatalf("NewSize: %v", err)
	}
	d := page.Probe().Display()
	if d == nil {
		t.Fatal("expected vector display")
	}

	var storyRGB, subtextRGB [3]int
	var sawStory, sawSubtext, sawLiteral bool
	for _, op := range d.Ops {
		if op.Kind != ownframe.DisplayOpText {
			continue
		}
		rgb := [3]int{
			int(math.Round(op.R * 255)),
			int(math.Round(op.G * 255)),
			int(math.Round(op.B * 255)),
		}
		switch strings.TrimSpace(op.Text) {
		case "Story Title":
			storyRGB = rgb
			sawStory = true
		case "42 comments":
			subtextRGB = rgb
			sawSubtext = true
		case "Literal a:visited text stays intact":
			sawLiteral = true
		}
	}
	if !sawStory || storyRGB != [3]int{0, 0, 0} {
		t.Fatalf("Story Title = %v (found=%v), want black [0 0 0]", storyRGB, sawStory)
	}
	if !sawSubtext || subtextRGB != [3]int{0x82, 0x82, 0x82} {
		t.Fatalf("42 comments = %v (found=%v), want grey [130 130 130]", subtextRGB, sawSubtext)
	}
	if !sawLiteral {
		t.Fatal("literal :visited text in body was altered")
	}
}

func TestRewriteVisitedCSSSkipsStringsAndComments(t *testing.T) {
	in := `/* a:visited */ .x::before { content: "a:visited"; } a:visited { color: gray; } .a:visited-custom { color: red; }`
	got := rewriteVisitedCSS(in)
	want := `/* a:visited */ .x::before { content: "a:visited"; } a:not(*) { color: gray; } .a:visited-custom { color: red; }`
	if got != want {
		t.Fatalf("rewriteVisitedCSS:\n got: %s\nwant: %s", got, want)
	}
}

func TestSubmitButtonLabelVerticallyCentered(t *testing.T) {
	// Mirrors Google's classic submit buttons (.lsb with explicit 30px height).
	doc := `<!doctype html><html><head><style>
.ds { display: inline-block; margin: 3px 0 4px 4px; }
.lsbb { background: #f3f5f6; border: 1px solid #70757a; height: 30px; display: block; }
.lsb { color: #1f1f1f; border: none; height: 30px; margin: 0; font: 15px sans-serif; vertical-align: top; }
</style></head><body>
<span class="ds"><span class="lsbb"><input id="btn" class="lsb" value="Google Search" type="submit"></span></span>
</body></html>`

	page, err := NewSize(t.Context(), doc, 600, 200)
	if err != nil {
		t.Fatalf("NewSize: %v", err)
	}
	d := page.Probe().Display()
	if d == nil {
		t.Fatal("expected vector display")
	}
	btnBox, ok := page.BoxByID("btn")
	if !ok {
		t.Fatal("missing #btn box")
	}
	px := func(pt float64) float64 { return pt / d.PointsPerPixel }
	for _, op := range d.Ops {
		if op.Kind == ownframe.DisplayOpText && strings.TrimSpace(op.Text) == "Google Search" {
			// Baseline Y sits below the vertical center of the button by roughly
			// half the cap/ascent height; top-aligned text previously sat at
			// btnBox.Y + 14.7px instead of btnBox.Y + ~20px.
			offsetFromTop := px(op.Y) - btnBox.Y
			if offsetFromTop < btnBox.H*0.55 || offsetFromTop > btnBox.H*0.80 {
				t.Fatalf("Google Search baseline offset %.1fpx inside %.1fpx button (want vertically centered ~55%%-80%% from top)", offsetFromTop, btnBox.H)
			}
			return
		}
	}
	t.Fatal("missing Google Search text op")
}

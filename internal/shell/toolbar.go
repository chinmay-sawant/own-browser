package shell

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

var (
	accent    = color.RGBA{21, 92, 115, 255}
	ink       = color.RGBA{31, 51, 67, 255}
	muted     = color.RGBA{90, 112, 129, 255}
	frame     = color.RGBA{237, 242, 246, 255}
	border    = color.RGBA{198, 211, 220, 255}
	highlight = color.RGBA{207, 228, 240, 255}
	warning   = color.RGBA{167, 54, 32, 255}
)

type bookmark struct {
	Label string
	URL   string
}

var bookmarks = []bookmark{
	{Label: "Demo", URL: "https://a.test/start"},
	{Label: "Interactive", URL: "https://a.test/events"},
	{Label: "Tasks", URL: "https://a.test/todo/"},
	{Label: "SQLite", URL: "https://sqlite.org/"},
	{Label: "Go Docs", URL: "https://go.dev/doc/effective_go"},
	{Label: "Wikipedia", URL: "https://en.wikipedia.org/wiki/Portable_Network_Graphics"},
	{Label: "Ana de Armas", URL: "https://en.wikipedia.org/wiki/Ana_de_Armas"},
	{Label: "HN", URL: "https://news.ycombinator.com/"},
	{Label: "NPR", URL: "https://www.npr.org/"},
	{Label: "NPR Text", URL: "https://text.npr.org/"},
	{Label: "Example", URL: "https://example.com/"},
	{Label: "Google", URL: "https://www.google.com/"},
	{Label: "YouTube", URL: "https://www.youtube.com/"},
	{Label: "W3C Video", URL: "https://www.w3.org/2010/05/video/mediaevents.html"},
}

const (
	bookmarkTop      = 50
	bookmarkHeight   = 24
	statusTop        = 78
	maxTabTitleRunes = 32
)

// sanitizeTabTitle normalizes control characters and whitespace in a tab title
// and truncates overly long titles with an ellipsis so the tab strip stays
// compact at normal and 200% zoom widths.
func sanitizeTabTitle(raw string, maxRunes int) string {
	var b strings.Builder
	b.Grow(len(raw))
	spacePending := false
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			spacePending = b.Len() > 0
			continue
		}
		if spacePending {
			b.WriteByte(' ')
			spacePending = false
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" {
		return "New Tab"
	}
	if maxRunes > 1 {
		runes := []rune(cleaned)
		if len(runes) > maxRunes {
			return string(runes[:maxRunes-1]) + "…"
		}
	}
	return cleaned
}

func bookmarkRects(width int) []image.Rectangle {
	rects := make([]image.Rectangle, 0, len(bookmarks))
	x := 16
	limit := devButtonRect(width).Min.X - 8
	for _, b := range bookmarks {
		pw := max(40, len(b.Label)*7+20)
		if x+pw > limit {
			break
		}
		rects = append(rects, image.Rect(x, bookmarkTop, x+pw, bookmarkTop+bookmarkHeight))
		x += pw + 6
	}
	return rects
}

func bookmarkAt(x, y, width int) int {
	if y < bookmarkTop || y >= bookmarkTop+bookmarkHeight {
		return -1
	}
	pt := image.Pt(x, y)
	for i, rect := range bookmarkRects(width) {
		if pt.In(rect) {
			return i
		}
	}
	return -1
}

func pill(dst *ebiten.Image, x, y, w, h float32, c color.Color) {
	r := h / 2
	vector.FillCircle(dst, x+r, y+r, r, c, true)
	vector.FillCircle(dst, x+w-r, y+r, r, c, true)
	vector.FillRect(dst, x+r, y, w-h, h, c, false)
}

func (g *game) label(dst *ebiten.Image, s string, x, y, size int, c color.Color) {
	if len(s) > 8192 {
		s = strings.ToValidUTF8(s[:8192], "")
	}
	var op text.DrawOptions
	op.GeoM.Translate(float64(x), float64(y))
	op.ColorScale.ScaleWithColor(c)
	text.Draw(dst, s, &text.GoTextFace{Source: g.font, Size: float64(size)}, &op)
}

func arrow(dst *ebiten.Image, x, y, dir float32, c color.Color) {
	vector.StrokeLine(dst, x-dir*8, y, x+dir*8, y, 1.8, c, true)
	for _, sign := range []float32{-1, 1} {
		vector.StrokeLine(dst, x+dir*8, y, x+dir, y+sign*7, 1.8, c, true)
	}
}

func (g *game) toolbar(dst *ebiten.Image) {
	w := g.chromeWidth()
	vector.FillRect(dst, 0, 0, float32(w), barHeight, frame, false)
	vector.FillRect(dst, 0, barHeight-1, float32(w), 1, border, false)
	mx, my := ebiten.CursorPosition()
	hover := toolbarButton(mx, my, w)
	if hover >= home && hover <= reload {
		vector.FillCircle(dst, float32(28+36*(hover-home)), 26, 17, highlight, true)
	}
	// Home, Back, Forward and Reload share the same 36-pixel hit targets.
	vector.StrokeLine(dst, 19, 26, 28, 18, 2, accent, true)
	vector.StrokeLine(dst, 28, 18, 37, 26, 2, accent, true)
	vector.FillRect(dst, 22, 25, 12, 9, accent, false)
	vector.FillRect(dst, 26, 29, 4, 5, frame, false)
	active := func(yes bool) color.Color {
		if yes {
			return ink
		}
		return color.RGBA{161, 177, 189, 255}
	}
	arrow(dst, 64, 26, -1, active(g.history.CanBack()))
	arrow(dst, 100, 26, 1, active(g.history.CanForward()))
	if g.history.Pending() {
		vector.FillRect(dst, 130, 20, 12, 12, warning, false)
	} else {
		vector.StrokeCircle(dst, 136, 26, 7.5, 1.8, ink, true)
		vector.FillRect(dst, 139, 17, 7, 6, frame, false)
		vector.StrokeLine(dst, 138, 23, 143, 23, 2, ink, true)
		vector.StrokeLine(dst, 143, 23, 143, 17, 2, ink, true)
	}
	edge := border
	if g.address.active {
		edge = accent
	}
	pill(dst, 162, 8, float32(w-172), 36, edge)
	pill(dst, 163, 9, float32(w-174), 34, color.White)
	g.drawAddress(dst)
	vector.FillCircle(dst, float32(w-29), 26, 14, accent, true)
	arrow(dst, float32(w-29), 26, 1, color.White)

	hoverBookmark := bookmarkAt(mx, my, w)
	hoverDev := hitDevButton(mx, my, w)
	bmFace := &text.GoTextFace{Source: g.font, Size: 12}
	for i, rect := range bookmarkRects(w) {
		edgeColor, fillColor, textColor := border, color.Color(color.White), ink
		if i == hoverBookmark {
			edgeColor, fillColor, textColor = accent, highlight, accent
		}
		pill(dst, float32(rect.Min.X), float32(rect.Min.Y), float32(rect.Dx()), float32(rect.Dy()), edgeColor)
		pill(dst, float32(rect.Min.X+1), float32(rect.Min.Y+1), float32(rect.Dx()-2), float32(rect.Dy()-2), fillColor)
		tw, _ := text.Measure(bookmarks[i].Label, bmFace, 0)
		tx := rect.Min.X + (rect.Dx()-int(tw))/2
		g.label(dst, bookmarks[i].Label, tx, rect.Min.Y+5, 12, textColor)
	}
	devRect := devButtonRect(w)
	devEdge, devFill, devText := color.Color(border), color.Color(color.White), color.Color(ink)
	if g.devTools {
		devEdge, devFill, devText = accent, accent, color.White
	} else if hoverDev {
		devEdge, devFill, devText = accent, highlight, accent
	}
	pill(dst, float32(devRect.Min.X), float32(devRect.Min.Y), float32(devRect.Dx()), float32(devRect.Dy()), devEdge)
	pill(dst, float32(devRect.Min.X+1), float32(devRect.Min.Y+1), float32(devRect.Dx()-2), float32(devRect.Dy()-2), devFill)
	tw, _ := text.Measure("Dev", bmFace, 0)
	g.label(dst, "Dev", devRect.Min.X+(devRect.Dx()-int(tw))/2, devRect.Min.Y+5, 12, devText)

	e, ok := g.history.Current()
	status := ""
	if ok {
		status = e.URL.Scheme + "://" + e.URL.Host
		if e.Embedded {
			status = "Offline  /  " + status
		}
	}
	if g.history.Pending() {
		status += "    Loading…"
	} else if ok {
		status += fmt.Sprintf("    %d", e.Status)
	}
	// The committed origin stays visible while a different URL is being edited.
	left := min(w/2, 330)
	g.label(dst.SubImage(image.Rect(0, statusTop, left, barHeight)).(*ebiten.Image), status, 20, statusTop+3, 13, accent)
	info, c := e.Title, muted
	if g.message != "" {
		info, c = g.message, warning
	}
	if i := g.linkAt(image.Pt(mx, my-barHeight)); i >= 0 && g.message == "" {
		info = g.links[i].href
	}
	if hoverBookmark >= 0 && g.message == "" {
		info = bookmarks[hoverBookmark].URL
	}
	if hoverDev && g.message == "" {
		info = "Developer Stats    F12"
	}
	switch hover {
	case home:
		info = "Home    Alt+Home"
	case back:
		info = "Back    Alt+Left"
	case forward:
		info = "Forward    Alt+Right"
	case reload:
		info = "Reload    Ctrl+R"
		if g.history.Pending() {
			info = "Stop    Esc"
		}
	}
	g.label(dst.SubImage(image.Rect(left, statusTop, w-8, barHeight)).(*ebiten.Image), info, left+8, statusTop+3, 13, c)
}

func (g *game) drawAddress(dst *ebiten.Image) {
	e := g.address
	box := image.Rect(178, 12, g.chromeWidth()-54, 40)
	field := dst.SubImage(box).(*ebiten.Image)
	x := box.Min.X
	face := &text.GoTextFace{Source: g.font, Size: 15}
	if e.active {
		prefix, _ := text.Measure(e.value[:e.cursor], face, 0)
		if !e.selected {
			x -= max(0, int(prefix)+3-box.Dx())
		}
		if e.selected {
			field.Fill(highlight)
		} else {
			vector.FillRect(field, float32(x)+float32(prefix), 16, 1.5, 20, accent, false)
		}
	}
	g.label(field, strings.ToValidUTF8(e.value, ""), x, 16, 15, ink)
}

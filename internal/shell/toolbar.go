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
	w := g.width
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
	g.label(dst.SubImage(image.Rect(0, 48, left, barHeight)).(*ebiten.Image), status, 20, 51, 13, accent)
	info, c := e.Title, muted
	if g.message != "" {
		info, c = g.message, warning
	}
	if i := g.linkAt(image.Pt(mx, my-barHeight)); i >= 0 && g.message == "" {
		info = g.links[i].href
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
	g.label(dst.SubImage(image.Rect(left, 48, w-8, barHeight)).(*ebiten.Image), info, left+8, 51, 13, c)
}

func (g *game) drawAddress(dst *ebiten.Image) {
	e := g.address
	box := image.Rect(178, 12, g.width-54, 40)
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

package shell

import (
	"fmt"
	"image"
	"image/color"
	"runtime"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

const devSampleInterval = 500 * time.Millisecond

type devStats struct {
	lastSample time.Time
	heapAlloc  uint64
	heapInuse  uint64
	sys        uint64
	numGC      uint32
	goroutines int
}

func (d *devStats) sample(now time.Time) {
	if !d.lastSample.IsZero() && now.Sub(d.lastSample) < devSampleInterval {
		return
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	d.lastSample = now
	d.heapAlloc = m.HeapAlloc
	d.heapInuse = m.HeapInuse
	d.sys = m.Sys
	d.numGC = m.NumGC
	d.goroutines = runtime.NumGoroutine()
}

func formatBytes(n uint64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func devButtonRect(width int) image.Rectangle {
	const btnW = 54
	x := width - 10 - btnW
	return image.Rect(x, bookmarkTop, x+btnW, bookmarkTop+bookmarkHeight)
}

func hitDevButton(x, y, width int) bool {
	return image.Pt(x, y).In(devButtonRect(width))
}

func (r *reader) toggleDevTools() {
	r.devTools = !r.devTools
	r.dirty = true
}

func (g *game) devToolsLines() []string {
	lines := []string{
		fmt.Sprintf("DevTools (F12)  FPS %.0f  Goroutines %d", ebiten.ActualFPS(), g.dev.goroutines),
		fmt.Sprintf("Mem  Heap %s  Inuse %s  Sys %s  GC %d",
			formatBytes(g.dev.heapAlloc), formatBytes(g.dev.heapInuse), formatBytes(g.dev.sys), g.dev.numGC),
	}
	if g.page != nil {
		st := g.page.Probe().Stats()
		lines = append(lines,
			fmt.Sprintf("Perf Redraw %v (S %v  L %v  P %v)",
				st.LastRedraw.Round(time.Microsecond),
				st.StyleTime.Round(time.Microsecond),
				st.LayoutTime.Round(time.Microsecond),
				st.PaintTime.Round(time.Microsecond)),
			fmt.Sprintf("Page Boxes %d  Ops %d  Redraws %d  Alloc/frame %s",
				st.Boxes, st.Ops, st.Redraws, formatBytes(st.AllocFrame)),
		)
	}
	if da := g.docAssets; da != nil {
		pendingCSS := 0
		if da.slots != nil {
			pendingCSS = da.slots.Pending()
		}
		var used, reserved int64
		if da.budget != nil {
			used = da.budget.Used()
			reserved = da.budget.Reserved()
		}
		fontRej := da.fonts.Len()
		lines = append(lines, fmt.Sprintf("Assets Img %d  CSS pending %d  Budget %s/%s  FontErr %d",
			len(da.images), pendingCSS, formatBytes(uint64(max(0, used))), formatBytes(uint64(max(0, reserved))), fontRej))
	}
	return lines
}

func (g *game) drawDevTools(dst *ebiten.Image) {
	if !g.devTools {
		return
	}
	lines := g.devToolsLines()
	const (
		lineH = 16
		padX  = 10
		padY  = 8
	)
	panelW := min(370, max(240, g.width-20))
	panelH := len(lines)*lineH + padY*2
	x := g.width - panelW - 12
	y := barHeight + g.height - panelH - 12
	if y < barHeight+8 {
		y = barHeight + 8
	}
	bg := color.RGBA{20, 32, 43, 224}
	edge := color.RGBA{72, 118, 138, 255}
	fg := color.RGBA{232, 243, 248, 255}
	head := color.RGBA{130, 212, 240, 255}

	vector.FillRect(dst, float32(x), float32(y), float32(panelW), float32(panelH), bg, false)
	vector.StrokeRect(dst, float32(x), float32(y), float32(panelW), float32(panelH), 1, edge, false)
	clip := dst.SubImage(image.Rect(x+padX, y+padY, x+panelW-padX, y+panelH-padY)).(*ebiten.Image)
	for i, line := range lines {
		c := fg
		if i == 0 {
			c = head
		}
		g.label(clip, line, x+padX, y+padY+i*lineH, 11, c)
	}
}

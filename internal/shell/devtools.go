package shell

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chinmay-sawant/ownframe"
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

const (
	devSampleInterval = 100 * time.Millisecond
	devHistoryLen     = 60
	devDockMaxWidth   = 340
	devDockMinWidth   = 220
	devDockPageMin    = 320
	devDockRoomyW     = 1180
	devDockShare      = 0.28
	devTabBarHeight   = 30
)

type devTab int

const (
	devTabPerf devTab = iota
	devTabAssets
	devTabElements
	devTabOps
)

var devTabNames = [...]string{"Perf", "Assets", "Elements", "Ops"}

type memSnapshot struct {
	sampledAt  time.Time
	heapAlloc  uint64
	heapInuse  uint64
	peakHeap   uint64
	sys        uint64
	rss        uint64
	peakRSS    uint64
	numGC      uint32
	gcPauseNs  uint64
	goroutines int
	samples    uint64
	history    [devHistoryLen]uint64
	histCount  int
	histPos    int
}

type devStats struct {
	tab        devTab
	scroll     int
	lastFrame  time.Time
	frameRing  [60]time.Duration
	framePos   int
	frameCount int
	frameAvg   time.Duration
	frameP95   time.Duration
	drawDur    time.Duration

	mu       sync.RWMutex
	mem      memSnapshot
	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

// startMonitor launches a dedicated background goroutine that samples Go heap,
// GC pause time, goroutines, and process RSS at 10 Hz even while the UI thread
// is busy in layout or rendering.
func (d *devStats) startMonitor(ctx context.Context) {
	d.mu.Lock()
	if d.stopCh != nil {
		d.mu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	d.stopCh = stopCh
	d.doneCh = doneCh
	d.mu.Unlock()

	d.sampleOnce(time.Now())
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(devSampleInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case now := <-ticker.C:
				d.sampleOnce(now)
			}
		}
	}()
}

func (d *devStats) stopMonitor() {
	d.mu.RLock()
	stopCh, doneCh := d.stopCh, d.doneCh
	d.mu.RUnlock()
	if stopCh == nil {
		return
	}
	d.stopOnce.Do(func() { close(stopCh) })
	<-doneCh
}

func (d *devStats) sampleOnce(now time.Time) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	rss := readProcessRSS()
	goroutines := runtime.NumGoroutine()

	d.mu.Lock()
	s := d.mem
	s.sampledAt = now
	s.heapAlloc = m.HeapAlloc
	s.heapInuse = m.HeapInuse
	if m.HeapAlloc > s.peakHeap {
		s.peakHeap = m.HeapAlloc
	}
	s.sys = m.Sys
	s.rss = rss
	if rss > s.peakRSS {
		s.peakRSS = rss
	}
	s.numGC = m.NumGC
	s.gcPauseNs = m.PauseTotalNs
	s.goroutines = goroutines
	s.samples++
	val := rss
	if val == 0 {
		val = m.HeapAlloc
	}
	s.history[s.histPos] = val
	s.histPos = (s.histPos + 1) % devHistoryLen
	if s.histCount < devHistoryLen {
		s.histCount++
	}
	d.mem = s
	d.mu.Unlock()
}

func (d *devStats) snapshot() memSnapshot {
	d.mu.RLock()
	s := d.mem
	d.mu.RUnlock()
	return s
}

func (d *devStats) sample(now time.Time) {
	d.recordFrame(now)
	d.computeFramePercentiles()
	if d.snapshot().samples == 0 {
		d.sampleOnce(now)
	}
}

func devDockCalcWidth(winW int) int {
	if winW < devDockMinWidth+devDockPageMin {
		return max(0, min(devDockMinWidth, winW/2))
	}
	if winW >= devDockRoomyW {
		return devDockMaxWidth
	}
	w := int(math.Floor(float64(winW) * devDockShare))
	w = max(devDockMinWidth, min(devDockMaxWidth, w))
	if winW-w < devDockPageMin {
		w = max(devDockMinWidth, winW-devDockPageMin)
	}
	return w
}

func (d *devStats) recordFrame(now time.Time) {
	if !d.lastFrame.IsZero() {
		dt := now.Sub(d.lastFrame)
		if dt > 0 && dt < 5*time.Second {
			d.frameRing[d.framePos] = dt
			d.framePos = (d.framePos + 1) % len(d.frameRing)
			if d.frameCount < len(d.frameRing) {
				d.frameCount++
			}
		}
	}
	d.lastFrame = now
}

func (d *devStats) computeFramePercentiles() {
	if d.frameCount == 0 {
		return
	}
	buf := make([]time.Duration, d.frameCount)
	copy(buf, d.frameRing[:d.frameCount])
	var total time.Duration
	for _, v := range buf {
		total += v
	}
	d.frameAvg = total / time.Duration(len(buf))
	slices.Sort(buf)
	idx := (len(buf)*95 + 99) / 100
	if idx >= len(buf) {
		idx = len(buf) - 1
	}
	d.frameP95 = buf[idx]
}

func readProcessRSS() uint64 {
	raw, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize())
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

func (r *reader) chromeWidth() int {
	if r.winWidth > 0 {
		return r.winWidth
	}
	return r.width
}

func (r *reader) dockWidth() int {
	if !r.devTools {
		return 0
	}
	return devDockCalcWidth(r.chromeWidth())
}

func (r *reader) devDockRect() image.Rectangle {
	dw := r.dockWidth()
	if dw <= 0 {
		return image.Rectangle{}
	}
	cw := r.chromeWidth()
	return image.Rect(cw-dw, barHeight, cw, barHeight+r.height)
}

func (r *reader) devTabRects() [len(devTabNames)]image.Rectangle {
	var rects [len(devTabNames)]image.Rectangle
	dock := r.devDockRect()
	if dock.Empty() {
		return rects
	}
	tabW := dock.Dx() / len(devTabNames)
	for i := range devTabNames {
		x0 := dock.Min.X + i*tabW
		x1 := x0 + tabW
		if i == len(devTabNames)-1 {
			x1 = dock.Max.X
		}
		rects[i] = image.Rect(x0, dock.Min.Y, x1, dock.Min.Y+devTabBarHeight)
	}
	return rects
}

func (r *reader) devTabAt(x, y int) devTab {
	pt := image.Pt(x, y)
	for i, rect := range r.devTabRects() {
		if pt.In(rect) {
			return devTab(i)
		}
	}
	return -1
}

func (r *reader) toggleDevTools() {
	r.devTools = !r.devTools
	if r.winWidth > 0 {
		pageW := max(1, r.winWidth-r.dockWidth())
		r.resize(pageW, r.height)
	}
	r.dirty = true
}

func (r *reader) clickDevTools(x, y int) bool {
	dock := r.devDockRect()
	if dock.Empty() || !image.Pt(x, y).In(dock) {
		return false
	}
	if tab := r.devTabAt(x, y); tab >= 0 {
		r.dev.tab = tab
		r.dev.scroll = 0
	}
	return true
}

type devRow struct {
	text    string
	heading bool
	warn    bool
}

func (r *reader) devToolsRows() []devRow {
	switch r.dev.tab {
	case devTabAssets:
		return r.devAssetRows()
	case devTabElements:
		return r.devElementRows()
	case devTabOps:
		return r.devOpRows()
	default:
		return r.devPerfRows()
	}
}

func (r *reader) devPerfRows() []devRow {
	mem := r.dev.snapshot()
	rows := []devRow{
		{text: "FRAME & RUNTIME (10Hz BG MONITOR)", heading: true},
		{text: fmt.Sprintf("FPS: %.1f   Goroutines: %d   Samples: %d", ebiten.ActualFPS(), mem.goroutines, mem.samples)},
		{text: fmt.Sprintf("Frame avg: %v   p95: %v", r.dev.frameAvg.Round(100*time.Microsecond), r.dev.frameP95.Round(100*time.Microsecond))},
		{text: fmt.Sprintf("Draw replay: %v", r.dev.drawDur.Round(100*time.Microsecond))},
		{text: "MEMORY (LIVE + PEAK)", heading: true},
		{text: fmt.Sprintf("Heap: %s (peak %s)", formatBytes(mem.heapAlloc), formatBytes(mem.peakHeap))},
		{text: fmt.Sprintf("Inuse: %s   Sys: %s", formatBytes(mem.heapInuse), formatBytes(mem.sys))},
		{text: fmt.Sprintf("GC cycles: %d   Pause: %v", mem.numGC, time.Duration(mem.gcPauseNs).Round(100*time.Microsecond))},
	}
	if mem.rss > 0 {
		rows = append(rows, devRow{text: fmt.Sprintf("RSS: %s (peak %s)", formatBytes(mem.rss), formatBytes(mem.peakRSS))})
	}
	if r.page != nil {
		st := r.page.Probe().Stats()
		rows = append(rows,
			devRow{text: "OWNFRAME PIPELINE", heading: true},
			devRow{text: fmt.Sprintf("LastRedraw: %v   Alloc/frame: %s", st.LastRedraw.Round(100*time.Microsecond), formatBytes(st.AllocFrame))},
			devRow{text: fmt.Sprintf("Template: %v   Style: %v", st.LastTemplate.Round(100*time.Microsecond), st.StyleTime.Round(100*time.Microsecond))},
			devRow{text: fmt.Sprintf("Layout: %v   Paint: %v", st.LayoutTime.Round(100*time.Microsecond), st.PaintTime.Round(100*time.Microsecond))},
			devRow{text: fmt.Sprintf("Other: %v", st.OtherTime.Round(100*time.Microsecond))},
			devRow{text: "COUNTERS", heading: true},
			devRow{text: fmt.Sprintf("Redraws: %d   FullLayouts: %d", st.Redraws, st.FullLayouts)},
			devRow{text: fmt.Sprintf("Parses: %d   Cascades: %d   Layouts: %d", st.Parses, st.Cascades, st.Layouts)},
			devRow{text: fmt.Sprintf("Boxes: %d   Ops: %d   DirtyOps: %d", st.Boxes, st.Ops, st.DirtyOps)},
		)
	}
	rows = append(rows,
		devRow{text: "VIEWPORT", heading: true},
		devRow{text: fmt.Sprintf("Page: %dx%d   Scroll: %d", r.width, r.height, r.scroll)},
	)
	if r.page != nil {
		if d := r.page.Probe().Display(); d != nil {
			rows = append(rows, devRow{text: fmt.Sprintf("DocHeight: %d   Scale: %.2f", d.Height, d.PointsPerPixel)})
		}
	}
	return rows
}

func (r *reader) devAssetRows() []devRow {
	rows := []devRow{{text: "DOCUMENT", heading: true}}
	if e, ok := r.history.Current(); ok {
		rows = append(rows,
			devRow{text: fmt.Sprintf("URL: %s", e.URL.String())},
			devRow{text: fmt.Sprintf("Status: %d   Embedded: %v   Gen: %d", e.Status, e.Embedded, r.assetGen)},
			devRow{text: fmt.Sprintf("HTML size: %s", formatBytes(uint64(len(e.HTML))))},
		)
	} else {
		rows = append(rows, devRow{text: "(no committed document)"})
	}
	if r.lastLayoutErr != "" {
		rows = append(rows, devRow{text: "LAST LAYOUT ERROR", heading: true}, devRow{text: r.lastLayoutErr, warn: true})
	}
	da := r.docAssets
	if da == nil {
		rows = append(rows, devRow{text: "SUBRESOURCES", heading: true}, devRow{text: "No external assets for this page."})
		return rows
	}
	pendingCSS := 0
	if da.slots != nil {
		pendingCSS = da.slots.Pending()
	}
	var used, reserved int64
	if da.budget != nil {
		used = da.budget.Used()
		reserved = da.budget.Reserved()
	}
	rows = append(rows,
		devRow{text: "BUDGET & QUEUE", heading: true},
		devRow{text: fmt.Sprintf("Used: %s   Reserved: %s / %s", formatBytes(uint64(max(0, used))), formatBytes(uint64(max(0, reserved))), formatBytes(uint64(docBudgetBytes)))},
		devRow{text: fmt.Sprintf("In-flight: %d   CSS pending: %d", da.inFlight, pendingCSS)},
		devRow{text: fmt.Sprintf("Images: %d   Fonts: %d", len(da.images), len(da.fontURIs))},
	)
	if rejs := da.fonts.Rejections(); len(rejs) > 0 {
		rows = append(rows, devRow{text: fmt.Sprintf("FONT REJECTIONS (%d)", len(rejs)), heading: true})
		for _, rej := range rejs {
			rows = append(rows, devRow{text: fmt.Sprintf("%s: %v", rej.URL, rej.Err), warn: true})
		}
	}
	if len(da.images) > 0 {
		rows = append(rows, devRow{text: fmt.Sprintf("LOADED IMAGES (%d)", len(da.images)), heading: true})
		urls := make([]string, 0, len(da.images))
		for u := range da.images {
			urls = append(urls, u)
		}
		slices.Sort(urls)
		for _, u := range urls {
			img := da.images[u]
			name := u
			if idx := strings.LastIndex(name, "/"); idx >= 0 && idx+1 < len(name) {
				name = name[idx+1:]
			}
			rows = append(rows, devRow{text: fmt.Sprintf("%s  %dx%d  %s", name, img.Width, img.Height, formatBytes(uint64(len(img.Bytes))))})
		}
	}
	return rows
}

func (r *reader) devElementRows() []devRow {
	rows := []devRow{{text: "LAYOUT BOXES", heading: true}}
	if r.page == nil {
		return append(rows, devRow{text: "(no active page)"})
	}
	boxes := r.page.Boxes()
	rows = append(rows, devRow{text: fmt.Sprintf("Total boxes: %d   Links: %d", len(boxes), len(r.links))})
	limit := min(len(boxes), 200)
	for i := range limit {
		b := boxes[i]
		label := b.ID
		if label == "" {
			label = fmt.Sprintf("box#%d", i)
		} else {
			label = "#" + label
		}
		rows = append(rows, devRow{text: fmt.Sprintf("%-18s (%.0f, %.0f) %.0fx%.0f", label, b.X, b.Y, b.W, b.H)})
	}
	if len(boxes) > limit {
		rows = append(rows, devRow{text: fmt.Sprintf("... %d more boxes", len(boxes)-limit)})
	}
	return rows
}

func (r *reader) devOpRows() []devRow {
	rows := []devRow{{text: "DISPLAY LIST", heading: true}}
	if r.page == nil {
		return append(rows, devRow{text: "(no active page)"})
	}
	d := r.page.Probe().Display()
	if d == nil {
		return append(rows, devRow{text: "(display list is nil)", warn: true})
	}
	var textOps, imgOps, fillOps, linkOps, fixedOps int
	for _, op := range d.Ops {
		if op.Fixed {
			fixedOps++
		}
		if op.LinkURI() != "" {
			linkOps++
		}
		if data, _, _ := op.ImageBytes(); len(data) > 0 {
			imgOps++
			continue
		}
		switch op.Kind {
		case ownframe.DisplayOpText:
			textOps++
		case ownframe.DisplayOpFillRect:
			fillOps++
		}
	}
	rows = append(rows,
		devRow{text: fmt.Sprintf("Total ops: %d   Fixed: %d", len(d.Ops), fixedOps)},
		devRow{text: fmt.Sprintf("Text: %d   Image: %d   Fill: %d   Link: %d", textOps, imgOps, fillOps, linkOps)},
		devRow{text: "SAMPLE OPS", heading: true},
	)
	limit := min(len(d.Ops), 150)
	for i := range limit {
		op := d.Ops[i]
		kind := "op"
		detail := ""
		if data, pw, ph := op.ImageBytes(); len(data) > 0 {
			kind = "img"
			detail = fmt.Sprintf("%dx%d", pw, ph)
		} else {
			switch op.Kind {
			case ownframe.DisplayOpText:
				kind = "text"
				detail = op.Text
				if len(detail) > 24 {
					detail = detail[:24] + "…"
				}
			case ownframe.DisplayOpFillRect:
				kind = "fill"
				detail = fmt.Sprintf("#%02x%02x%02x", int(math.Round(op.R*255)), int(math.Round(op.G*255)), int(math.Round(op.B*255)))
			default:
				if uri := op.LinkURI(); uri != "" {
					kind = "link"
					detail = uri
				}
			}
		}
		rows = append(rows, devRow{text: fmt.Sprintf("%3d %-4s (%.0f,%.0f) %.0fx%.0f %s", i, kind, op.X, op.Y, op.W, op.H, detail)})
	}
	return rows
}

func (g *game) drawDevTools(dst *ebiten.Image) {
	dock := g.devDockRect()
	if dock.Empty() {
		return
	}

	bg := color.RGBA{22, 27, 34, 255}
	tabBarBg := color.RGBA{30, 37, 46, 255}
	tabActiveBg := color.RGBA{22, 27, 34, 255}
	divColor := color.RGBA{56, 68, 82, 255}
	fg := color.RGBA{224, 232, 240, 255}
	headColor := color.RGBA{116, 199, 236, 255}
	warnColor := color.RGBA{242, 139, 130, 255}
	tabMuted := color.RGBA{148, 163, 184, 255}

	// Sidebar background & left border.
	vector.FillRect(dst, float32(dock.Min.X), float32(dock.Min.Y), float32(dock.Dx()), float32(dock.Dy()), bg, false)
	vector.FillRect(dst, float32(dock.Min.X), float32(dock.Min.Y), 1, float32(dock.Dy()), divColor, false)

	// Tab strip.
	vector.FillRect(dst, float32(dock.Min.X+1), float32(dock.Min.Y), float32(dock.Dx()-1), devTabBarHeight, tabBarBg, false)
	vector.FillRect(dst, float32(dock.Min.X+1), float32(dock.Min.Y+devTabBarHeight-1), float32(dock.Dx()-1), 1, divColor, false)

	tabFace := &text.GoTextFace{Source: g.font, Size: 12}
	for i, rect := range g.devTabRects() {
		isActive := devTab(i) == g.dev.tab
		textColor := tabMuted
		if isActive {
			vector.FillRect(dst, float32(rect.Min.X+1), float32(rect.Min.Y), float32(rect.Dx()-1), float32(rect.Dy()), tabActiveBg, false)
			vector.FillRect(dst, float32(rect.Min.X+1), float32(rect.Max.Y-2), float32(rect.Dx()-1), 2, headColor, false)
			textColor = headColor
		}
		tw, _ := text.Measure(devTabNames[i], tabFace, 0)
		tx := rect.Min.X + (rect.Dx()-int(tw))/2
		g.label(dst, devTabNames[i], tx, rect.Min.Y+8, 12, textColor)
	}

	// Scrollable rows inside the sidebar body.
	const (
		rowH = 18
		padX = 10
		padY = 8
	)
	bodyTop := dock.Min.Y + devTabBarHeight + padY
	if g.dev.tab == devTabPerf {
		const chartH = 44
		chart := image.Rect(dock.Min.X+padX, bodyTop, dock.Max.X-padX, bodyTop+chartH)
		if !chart.Empty() {
			g.drawMemSparkline(dst, chart, g.dev.snapshot())
			bodyTop = chart.Max.Y + 8
		}
	}
	body := image.Rect(dock.Min.X+padX, bodyTop, dock.Max.X-padX, dock.Max.Y-padY)
	if body.Empty() {
		return
	}
	rows := g.devToolsRows()
	totalH := len(rows) * rowH
	maxScroll := max(0, totalH-body.Dy())
	if g.dev.scroll > maxScroll {
		g.dev.scroll = maxScroll
	}
	if g.dev.scroll < 0 {
		g.dev.scroll = 0
	}

	clip := dst.SubImage(body).(*ebiten.Image)
	for i, row := range rows {
		y := body.Min.Y + i*rowH - g.dev.scroll
		if y+rowH < body.Min.Y || y > body.Max.Y {
			continue
		}
		c := fg
		size := 11
		if row.heading {
			c = headColor
			size = 10
		} else if row.warn {
			c = warnColor
		}
		g.label(clip, row.text, body.Min.X, y+2, size, c)
	}
}

func (g *game) drawMemSparkline(dst *ebiten.Image, rect image.Rectangle, mem memSnapshot) {
	bg := color.RGBA{15, 20, 26, 255}
	borderCol := color.RGBA{50, 62, 76, 255}
	barCol := color.RGBA{86, 182, 224, 255}
	peakCol := color.RGBA{242, 139, 130, 255}

	vector.FillRect(dst, float32(rect.Min.X), float32(rect.Min.Y), float32(rect.Dx()), float32(rect.Dy()), bg, false)
	vector.StrokeRect(dst, float32(rect.Min.X), float32(rect.Min.Y), float32(rect.Dx()), float32(rect.Dy()), 1, borderCol, false)
	if mem.histCount == 0 {
		return
	}
	var maxVal uint64
	for i := range mem.histCount {
		idx := (mem.histPos - mem.histCount + i + devHistoryLen) % devHistoryLen
		if mem.history[idx] > maxVal {
			maxVal = mem.history[idx]
		}
	}
	if maxVal == 0 {
		return
	}
	innerW := float32(rect.Dx() - 4)
	innerH := float32(rect.Dy() - 4)
	barW := innerW / float32(devHistoryLen)
	startSlot := devHistoryLen - mem.histCount
	for i := range mem.histCount {
		idx := (mem.histPos - mem.histCount + i + devHistoryLen) % devHistoryLen
		v := mem.history[idx]
		h := max(float32(1), innerH*float32(v)/float32(maxVal))
		x := float32(rect.Min.X+2) + float32(startSlot+i)*barW
		y := float32(rect.Max.Y-2) - h
		c := barCol
		if v == maxVal && mem.histCount > 1 {
			c = peakCol
		}
		vector.FillRect(dst, x, y, max(float32(1), barW-1), h, c, false)
	}
}

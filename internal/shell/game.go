package shell

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
	"github.com/chinmay-sawant/skialess/ebiten/replay"
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
	"golang.org/x/image/font/gofont/goregular"
)

const barHeight = 108

type game struct {
	*reader
	renderer     replay.Renderer
	lastDisplay  *ownframe.Display
	lastFallback image.Image
	fallbackTex  *ebiten.Image
	viewport     *ebiten.Image
	font         *text.GoTextFaceSource
}

// RunOptions configures the desktop browser window.
type RunOptions struct {
	DevTools bool
}

// Run keeps the browser controls outside the page's paint and input bounds.
func Run(ctx context.Context) error {
	return RunWithOptions(ctx, RunOptions{DevTools: true})
}

// RunWithOptions starts the desktop browser with the given options.
func RunWithOptions(ctx context.Context, opts RunOptions) error {
	face, err := text.NewGoTextFaceSource(bytes.NewReader(goregular.TTF))
	if err != nil {
		return err
	}
	const (
		initWinW = 1280
		initH    = 720
	)
	pageW := initWinW
	if opts.DevTools {
		pageW = initWinW - devDockCalcWidth(initWinW)
	}
	r := &reader{
		ctx:           ctx,
		winWidth:      initWinW,
		width:         pageW,
		height:        initH,
		focused:       -1,
		devTools:      opts.DevTools,
		asyncLayout:   true,
		assetDebounce: 300 * time.Millisecond,
		client:        resource.NewClient(),
		results:       make(chan result, 1),
		assets:        make(chan resource.Completion, 64),
		layoutResults: make(chan assetLayoutResult, 4),
	}
	defer r.cancelAssets()
	defer r.history.Stop()
	r.dev.startMonitor(ctx)
	defer r.dev.stopMonitor()
	g := &game{reader: r, font: face}
	r.submit(homeURL)
	ebiten.SetWindowTitle("Own Browser")
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)
	ebiten.SetWindowSizeLimits(420, 250, -1, -1)
	ebiten.SetWindowSize(r.winWidth, r.height+barHeight)
	return ebiten.RunGameWithOptions(g, &ebiten.RunGameOptions{SingleThread: true})
}

func (g *game) Layout(w, h int) (int, int) {
	g.winWidth = max(1, w)
	pageW := max(1, g.winWidth-g.dockWidth())
	g.resize(pageW, max(1, h-barHeight))
	return g.winWidth, g.height + barHeight
}

func (g *game) Update() error {
	if g.ctx.Err() != nil {
		return ebiten.Termination
	}
	g.keyboard()
	x, y := ebiten.CursorPosition()
	if inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) {
		g.click(x, y)
	}
	if _, dy := ebiten.Wheel(); y >= barHeight && dy != 0 {
		if dock := g.devDockRect(); !dock.Empty() && image.Pt(x, y).In(dock) {
			g.dev.scroll = max(0, g.dev.scroll-int(dy*36))
		} else {
			g.setScroll(g.scroll - int(dy*48))
		}
	}
	cw := g.chromeWidth()
	cursor := ebiten.CursorShapeDefault
	if a := toolbarButton(x, y, cw); a == address {
		cursor = ebiten.CursorShapeText
	} else if a != none || hitDevButton(x, y, cw) || bookmarkAt(x, y, cw) >= 0 || g.devTabAt(x, y) >= 0 || g.linkAt(image.Pt(x, y-barHeight)) >= 0 {
		cursor = ebiten.CursorShapePointer
	}
	ebiten.SetCursorShape(cursor)
	select {
	case result := <-g.results:
		g.finish(result)
	default:
	}
	g.drainAssets()
	if g.devTools {
		g.dev.sample(time.Now())
	}
	return nil
}

func (g *game) Draw(screen *ebiten.Image) {
	screen.Fill(color.White)
	if g.page != nil {
		d := g.page.Probe().Display()
		fb := g.page.Probe().Image()
		if d != nil || fb != nil {
			size := image.Pt(g.width, g.height)
			if g.viewport == nil || g.viewport.Bounds().Size() != size {
				if g.viewport != nil {
					g.viewport.Deallocate()
				}
				g.viewport = ebiten.NewImage(size.X, size.Y)
				g.dirty = true
			}
			docH := pageHeight(g.page)
			if d != nil {
				if g.lastDisplay != d {
					if g.lastDisplay != nil {
						g.renderer.EvictDisplay(g.lastDisplay)
					}
					g.lastDisplay = d
				}
				if g.fallbackTex != nil {
					g.fallbackTex.Deallocate()
					g.fallbackTex = nil
					g.lastFallback = nil
				}
				if g.dirty {
					start := time.Now()
					g.viewport.Fill(color.White)
					g.renderer.DrawUnfixed(g.viewport, d, 0, -float64(g.scroll))
					g.renderer.DrawFixed(g.viewport, d)
					g.dev.drawDur = time.Since(start)
					g.dirty = false
				}
			} else if fb != nil {
				if g.lastFallback != fb {
					if g.fallbackTex != nil {
						g.fallbackTex.Deallocate()
					}
					g.fallbackTex = ebiten.NewImageFromImage(fb)
					g.lastFallback = fb
					g.dirty = true
				}
				if g.dirty {
					start := time.Now()
					g.viewport.Fill(color.White)
					var fbOp ebiten.DrawImageOptions
					fbOp.GeoM.Translate(0, -float64(g.scroll))
					g.viewport.DrawImage(g.fallbackTex, &fbOp)
					g.dev.drawDur = time.Since(start)
					g.dirty = false
				}
			}
			var op ebiten.DrawImageOptions
			op.GeoM.Translate(0, barHeight)
			screen.DrawImage(g.viewport, &op)
			if g.focused >= 0 && g.focused < len(g.links) {
				b := g.bounds(g.links[g.focused]).Inset(-2).Intersect(g.viewport.Bounds())
				if !b.Empty() {
					vector.StrokeRect(screen, float32(b.Min.X), float32(b.Min.Y+barHeight), float32(b.Dx()), float32(b.Dy()), 2, accent, true)
				}
			}
			if docH > g.height {
				thumb := max(20, g.height*g.height/docH)
				top := barHeight + g.scroll*(g.height-thumb)/(docH-g.height)
				vector.FillRect(screen, float32(g.width-6), float32(top), 5, float32(thumb), muted, false)
			}
		}
	}
	g.toolbar(screen)
	g.drawDevTools(screen)
}

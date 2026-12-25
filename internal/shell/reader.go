// Package shell owns the desktop reader and its navigation loop.
package shell

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

type result struct {
	tabID     uint64
	id        uint64
	entry     navigation.Entry
	disc      resource.Discovery
	page      *ownframe.Page
	layoutErr string
	err       error
	reload    bool
}

type assetLayoutResult struct {
	gen       uint64
	html      string
	page      *ownframe.Page
	layoutErr string
	err       error
}

type link struct {
	href   string
	bounds image.Rectangle
	fixed  bool
}

type reader struct {
	ctx                   context.Context
	client                loader
	results               chan result
	assets                chan resource.Completion
	layoutResults         chan assetLayoutResult
	history               navigation.History
	page                  *ownframe.Page
	winWidth              int
	width, height, scroll int
	links                 []link
	fixedFills            []image.Rectangle
	focused               int
	message               string
	address               editor
	dirty                 bool
	devTools              bool
	dev                   devStats
	asyncLayout           bool
	assetDebounce         time.Duration
	lastLayoutErr         string

	assetGen    uint64
	assetCancel context.CancelFunc
	docAssets   *docAssets
}

func (r *reader) submit(raw string) {
	target, err := navigation.Parse(strings.TrimSpace(raw))
	if err != nil {
		r.history.Stop()
		r.message = err.Error()
		return
	}
	r.blur()
	r.open(target, demoURL(target), false)
}

func (r *reader) follow(href string) {
	current, ok := r.history.Current()
	if !ok {
		return
	}
	u, err := navigation.Resolve(current.Base, href)
	if err != nil {
		r.message = err.Error()
		return
	}
	r.open(u, current.Embedded && demoURL(u), false)
}

func (r *reader) open(u *url.URL, embedded, reload bool) {
	r.message = ""
	current, ok := r.history.Current()
	samePage := ok && embedded == current.Embedded && navigation.SameDocument(u, current.URL)
	if !reload && samePage && (u.Fragment != "" || current.URL.Fragment != "") {
		dest := r.anchor(r.page, u.Fragment)
		entry, _ := r.history.Fragment(u, r.scroll, dest)
		r.show(r.page, entry, resource.Discovery{})
		return
	}
	ctx, id := r.history.Begin(r.ctx, reload)
	if !r.address.active {
		r.address.set(u.String())
	}
	client, results := r.client, r.results
	asyncLayout := r.asyncLayout
	w, h, devTools := r.width, r.height, r.devTools
	go func() {
		entry, disc, err := loadDocument(ctx, client, u, embedded)
		res := result{id: id, entry: entry, disc: disc, err: err, reload: reload}
		if err == nil && asyncLayout {
			page, layoutErr, prepErr := preparePage(ctx, entry.HTML, w, h, devTools)
			res.page = page
			res.layoutErr = layoutErr
			res.err = prepErr
		}
		select {
		case results <- res:
		case <-ctx.Done():
		}
	}()
}

func pageReady(p *ownframe.Page) bool {
	if p == nil {
		return false
	}
	return p.Probe().Display() != nil || p.Probe().Image() != nil
}

func pageHeight(p *ownframe.Page) int {
	if p == nil {
		return 0
	}
	if d := p.Probe().Display(); d != nil {
		return d.Height
	}
	if img := p.Probe().Image(); img != nil {
		return img.Bounds().Dy()
	}
	return 0
}

func preparePage(ctx context.Context, html string, w, h int, devTools bool) (*ownframe.Page, string, error) {
	var opts []ownframe.Option
	if devTools {
		opts = append(opts, ownframe.WithPerf(true))
	}
	page, err := render.NewSizeWithOptions(ctx, html, w, h, opts...)
	if err != nil {
		if errors.Is(err, ownframe.ErrSourceTooLarge) {
			return nil, err.Error(), errors.New("page exceeds renderer source limit")
		}
		return nil, err.Error(), errors.New("cannot lay out this page")
	}
	if !pageReady(page) {
		return nil, "renderer produced nil display", errors.New("page needs unsupported rendering features")
	}
	return page, "", nil
}

func (r *reader) prepare(e navigation.Entry) (*ownframe.Page, error) {
	page, layoutErr, err := preparePage(r.ctx, e.HTML, r.width, r.height, r.devTools)
	r.lastLayoutErr = layoutErr
	return page, err
}

func (r *reader) finish(res result) {
	if !r.history.Accepts(res.id) {
		return
	}
	if res.layoutErr != "" {
		r.lastLayoutErr = res.layoutErr
	}
	if res.err != nil {
		r.history.Stop()
		r.message = res.err.Error()
		if !r.address.active {
			if cur, ok := r.history.Current(); ok {
				r.address.set(cur.URL.String())
			}
		}
		return
	}
	e := res.entry
	page := res.page
	if page == nil {
		var err error
		page, err = r.prepare(e)
		if err != nil {
			r.history.Stop()
			r.message = err.Error()
			return
		}
	} else {
		r.lastLayoutErr = ""
	}
	if res.reload {
		e.Scroll = r.scroll
	} else if e.URL.Fragment != "" {
		e.Scroll = r.anchor(page, e.URL.Fragment)
	}
	if r.history.Commit(res.id, e, r.scroll) {
		r.show(page, e, res.disc)
	}
}

func (r *reader) move(delta int) {
	entry, ok := r.history.Peek(delta)
	if !ok {
		return
	}
	p, err := r.prepare(entry)
	if err != nil {
		r.message = err.Error()
		return
	}
	r.history.Move(delta, r.scroll)
	r.show(p, entry, resource.Discovery{})
}

func (r *reader) show(p *ownframe.Page, entry navigation.Entry, disc resource.Discovery) {
	samePage := p == r.page
	if !samePage {
		r.cancelAssets()
		r.assetGen++
	}
	r.page = p
	r.links, r.fixedFills = targets(p)
	r.focused = -1
	r.scroll = 0
	r.setScroll(entry.Scroll)
	r.dirty = true
	r.message = ""
	if !r.address.active {
		r.address.set(entry.URL.String())
	}
	if entry.Status >= 400 {
		r.message = fmt.Sprintf("HTTP %d", entry.Status)
	}
	if !samePage {
		r.startAssets(entry, disc)
	}
}

func (r *reader) resize(w, h int) {
	if w == r.width && h == r.height {
		return
	}
	r.width, r.height = w, h
	if e, ok := r.history.Current(); ok {
		if r.docAssets != nil && r.docAssets.lastGoodHTML != "" {
			e.HTML = r.docAssets.lastGoodHTML
		}
		page, err := r.prepare(e)
		if err != nil {
			r.message = err.Error()
			return
		}
		if r.docAssets != nil && len(r.docAssets.images) > 0 {
			for src, img := range r.docAssets.images {
				render.ApplyImage(page, src, img)
			}
			_ = page.Redraw(r.ctx)
		}
		r.page = page
		r.links, r.fixedFills = targets(page)
		r.focused = -1
		r.setScroll(r.scroll)
		r.dirty = true
	}
}

func (r *reader) anchor(p *ownframe.Page, id string) int {
	if id == "" {
		return 0
	}
	if b, ok := p.BoxByID(id); ok {
		return int(math.Round(b.Y))
	}
	if p == r.page && !strings.EqualFold(id, "top") {
		return r.scroll
	}
	return 0
}

func (r *reader) setScroll(y int) {
	if r.page == nil {
		return
	}
	docH := pageHeight(r.page)
	if docH <= 0 {
		return
	}
	y = max(0, min(y, docH-r.height))
	if y != r.scroll {
		r.scroll = y
		r.dirty = true
	}
}

func targets(page *ownframe.Page) ([]link, []image.Rectangle) {
	fixed := []image.Rectangle{}
	links := []link{}
	if page == nil {
		return links, fixed
	}
	d := page.Probe().Display()
	if d == nil {
		return links, fixed
	}
	px := func(v float64) int { return int(math.Round(v / d.PointsPerPixel)) }
	for _, op := range d.Ops {
		href := op.LinkURI()
		opaque := op.Fixed && op.Kind == ownframe.DisplayOpFillRect && op.Alpha == 1
		if href == "" && !opaque {
			continue
		}
		rect := image.Rect(px(op.X), px(op.Y), px(op.X+op.W), px(op.Y+op.H))
		if rect.Empty() {
			continue
		}
		if opaque {
			fixed = append(fixed, rect)
		}
		if href != "" {
			links = append(links, link{href: href, bounds: rect, fixed: op.Fixed})
		}
	}
	return links, fixed
}

func (r *reader) bounds(l link) image.Rectangle {
	if l.fixed {
		return l.bounds
	}
	return l.bounds.Sub(image.Pt(0, r.scroll))
}

func (r *reader) linkAt(pt image.Point) int {
	if !pt.In(image.Rect(0, 0, r.width, r.height)) {
		return -1
	}
	// Match the two replay passes. Fixed links win over a scrolled link,
	// and opaque fixed fills intercept clicks meant for content underneath.
	hit := -1
	for i := len(r.links) - 1; i >= 0; i-- {
		l := r.links[i]
		if !pt.In(r.bounds(l)) {
			continue
		}
		if l.fixed {
			return i
		}
		if hit < 0 {
			hit = i
		}
	}
	for _, fill := range r.fixedFills {
		if pt.In(fill) {
			return -1
		}
	}
	return hit
}

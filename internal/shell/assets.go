package shell

import (
	"context"
	"encoding/base64"
	"maps"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
	"golang.org/x/net/html"
)

const (
	docBudgetBytes int64 = 128 << 20
	// The renderer takes this much source in total.
	maxStyleBytes int64 = ownframe.MaxSourceSize
	maxIconBytes  int64 = 64 << 10
)

type docAssets struct {
	ctx          context.Context
	gen          uint64
	policy       string
	csp          *policy.CSPPolicy
	baseURL      *url.URL
	baseHTML     string
	lastGoodHTML string
	assembledCSS string
	scheduler    *resource.Scheduler
	budget       *resource.Budget
	slots        *resource.StylesheetSlots
	out          chan<- resource.Completion

	styleSlots     map[string][]int
	images         map[string]render.VerifiedImage
	scheduledFonts map[string]bool
	fontURIs       map[string]string
	maskIcons      map[string]string // icon URL to data URI, "" until fetched
	classes        map[string]bool
	fonts          render.FontDiagnostics

	inFlight      int
	pendingReload bool
	pendingRedraw bool
	layoutBusy    bool
	lastFlush     time.Time
}

func (r *reader) cancelAssets() {
	if r.assetCancel != nil {
		r.assetCancel()
		r.assetCancel = nil
	}
	r.docAssets = nil
}

func (r *reader) startAssets(entry navigation.Entry, disc resource.Discovery) {
	if entry.Embedded || entry.URL == nil {
		return
	}
	fetcher, ok := r.client.(resource.AssetFetcher)
	if !ok {
		return
	}
	hasExternal := false
	for _, s := range disc.Stylesheets {
		if !s.Inline && s.URL != nil {
			hasExternal = true
			break
		}
	}
	if !hasExternal {
		for _, img := range disc.Images {
			if img.URL != nil {
				hasExternal = true
				break
			}
		}
	}
	if !hasExternal {
		return
	}
	if r.assets == nil {
		r.assets = make(chan resource.Completion, 64)
	}

	ctx, cancel := context.WithCancel(r.ctx)
	r.assetCancel = cancel

	baseURL := entry.Base
	if baseURL == nil {
		baseURL = entry.URL
	}
	baseHTML := entry.BaseHTML
	if baseHTML == "" {
		baseHTML = entry.HTML
	}
	fetcher = resource.PolicyFetcher(fetcher, entry.URL, entry.CSP)
	budget := resource.NewBudget(docBudgetBytes)
	d := &docAssets{
		ctx:          ctx,
		gen:          r.assetGen,
		policy:       entry.URL.Scheme + "://" + entry.URL.Host,
		csp:          entry.CSP,
		baseURL:      baseURL,
		baseHTML:     baseHTML,
		lastGoodHTML: entry.HTML,
		budget:       budget,
		scheduler: resource.NewScheduler(fetcher, resource.SchedulerConfig{
			StyleConcurrency: 4,
			MediaConcurrency: 4,
			Budget:           budget,
		}),
		slots:          resource.NewStylesheetSlots(disc.Stylesheets),
		out:            r.assets,
		styleSlots:     make(map[string][]int),
		images:         make(map[string]render.VerifiedImage),
		scheduledFonts: make(map[string]bool),
		fontURIs:       make(map[string]string),
		maskIcons:      make(map[string]string),
		classes:        documentClasses(baseHTML),
	}
	r.docAssets = d

	for i, spec := range disc.Stylesheets {
		if spec.Inline || spec.URL == nil {
			continue
		}
		d.scheduleStyle(i, spec.URL)
	}
	seenImg := make(map[string]bool, len(disc.Images))
	for _, img := range disc.Images {
		if img.URL == nil {
			continue
		}
		imgURL := d.upgradeURL(img.URL)
		keyURL := imgURL.String()
		if seenImg[keyURL] {
			continue
		}
		seenImg[keyURL] = true
		d.inFlight++
		d.scheduler.Fetch(d.ctx, d.gen, d.requestKey(keyURL, resource.KindImage), imgURL, render.DefaultImageLimits.MaxBytes, d.out)
	}
}

func (d *docAssets) upgradeURL(u *url.URL) *url.URL {
	if u == nil || d.csp == nil || !d.csp.UpgradeInsecureRequests() {
		return u
	}
	return d.csp.UpgradeURL(u)
}

func (d *docAssets) requestKey(rawURL string, kind resource.Kind) resource.RequestKey {
	return resource.RequestKey{
		URL:         rawURL,
		Kind:        kind,
		Policy:      d.policy,
		Credentials: "omit",
	}
}

func (d *docAssets) scheduleStyle(slotID int, target *url.URL) {
	target = d.upgradeURL(target)
	if target == nil {
		d.slots.Fail(slotID)
		return
	}
	keyURL := target.String()
	d.styleSlots[keyURL] = append(d.styleSlots[keyURL], slotID)
	d.inFlight++
	d.scheduler.Fetch(d.ctx, d.gen, d.requestKey(keyURL, resource.KindStylesheet), target, maxStyleBytes, d.out)
}

func (d *docAssets) scheduleFont(target *url.URL) {
	target = d.upgradeURL(target)
	if target == nil {
		return
	}
	keyURL := target.String()
	if d.scheduledFonts[keyURL] {
		return
	}
	d.scheduledFonts[keyURL] = true
	d.inFlight++
	d.scheduler.Fetch(d.ctx, d.gen, d.requestKey(keyURL, resource.KindFont), target, render.MaxFontBytes, d.out)
}

func (d *docAssets) scheduleIcon(target *url.URL) {
	target = d.upgradeURL(target)
	if target == nil {
		return
	}
	keyURL := target.String()
	if _, ok := d.maskIcons[keyURL]; ok {
		return
	}
	d.maskIcons[keyURL] = ""
	d.inFlight++
	d.scheduler.Fetch(d.ctx, d.gen, d.requestKey(keyURL, resource.KindImage), target, maxIconBytes, d.out)
}

// rewriteCSS inlines the fetched fonts and mask icons into the stylesheet.
func (d *docAssets) rewriteCSS(css string) string {
	return resource.RewriteCSS(css, d.baseURL, func(resolved *url.URL) (string, bool) {
		resolved = d.upgradeURL(resolved)
		if resolved == nil {
			return "", false
		}
		if uri := d.maskIcons[resolved.String()]; uri != "" {
			return uri, true
		}
		uri, ok := d.fontURIs[resolved.String()]
		return uri, ok
	})
}

func documentClasses(source string) map[string]bool {
	classes := make(map[string]bool)
	z := html.NewTokenizer(strings.NewReader(source))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return classes
		case html.StartTagToken, html.SelfClosingTagToken:
			for _, a := range z.Token().Attr {
				if a.Key == "class" {
					for class := range strings.FieldsSeq(a.Val) {
						classes[class] = true
					}
				}
			}
		}
	}
}

func (d *docAssets) apply(page *ownframe.Page, comp resource.Completion) (needHTMLReload, needRedraw bool) {
	switch comp.Key.Kind {
	case resource.KindStylesheet:
		slotIDs := d.styleSlots[comp.Key.URL]
		if len(slotIDs) == 0 {
			return false, false
		}
		delete(d.styleSlots, comp.Key.URL)
		if comp.Err != nil {
			for _, id := range slotIDs {
				d.slots.Fail(id)
			}
			return false, false
		}
		rawCSS := string(comp.Response.Body)
		finalURL := comp.Response.URL
		if finalURL == nil {
			finalURL, _ = url.Parse(comp.Key.URL)
		}
		normalizedCSS, fontURLs := normalizeCSSURLs(rawCSS, finalURL)
		for _, fontURL := range fontURLs {
			d.scheduleFont(fontURL)
		}
		for _, icon := range resource.MaskIconURLs(normalizedCSS, finalURL, d.classes) {
			d.scheduleIcon(icon)
		}
		for _, id := range slotIDs {
			children, err := d.slots.Complete(id, finalURL, normalizedCSS)
			if err != nil {
				continue
			}
			for _, child := range children {
				d.scheduleStyle(child.ID, child.URL)
			}
		}
		return true, false

	case resource.KindImage:
		if comp.Err != nil {
			return false, false
		}
		if _, ok := d.maskIcons[comp.Key.URL]; ok && resource.LooksLikeSVG(comp.Response.Body) {
			d.maskIcons[comp.Key.URL] = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(comp.Response.Body)
			return true, false
		}
		img, err := render.VerifyImage(comp.Response.Body, render.DefaultImageLimits)
		if err != nil {
			return false, false
		}
		if page != nil {
			render.ApplyImage(page, comp.Key.URL, img)
		}
		d.images[comp.Key.URL] = img
		return false, true

	case resource.KindFont:
		if comp.Err != nil {
			d.fonts.RecordRejection(comp.Key.URL, comp.Err)
			return false, false
		}
		vf, err := render.VerifyFont(comp.Response.Body, render.MaxFontBytes)
		if err != nil {
			d.fonts.RecordRejection(comp.Key.URL, err)
			return false, false
		}
		uri, ok := render.FontDataURI(vf)
		if !ok {
			d.fonts.RecordRejection(comp.Key.URL, render.ErrFontFormat)
			return false, false
		}
		d.fontURIs[comp.Key.URL] = uri
		return true, false
	}
	return false, false
}

func (d *docAssets) currentHTML() string {
	return injectCSS(d.baseHTML, d.rewriteCSS(d.slots.Assemble()))
}

func (r *reader) drainAssets() bool {
	var processed bool
	if r.layoutResults != nil {
		for {
			select {
			case lr := <-r.layoutResults:
				processed = true
				if lr.gen != r.assetGen || r.docAssets == nil || r.docAssets.gen != lr.gen {
					continue
				}
				r.docAssets.layoutBusy = false
				if lr.err == nil && pageReady(lr.page) {
					r.page = lr.page
					r.docAssets.lastGoodHTML = lr.html
					r.lastLayoutErr = ""
					r.refreshPageLayout()
				} else if lr.layoutErr != "" {
					r.lastLayoutErr = lr.layoutErr
				} else if lr.err != nil {
					r.lastLayoutErr = lr.err.Error()
				}
			default:
				goto drainComp
			}
		}
	}
drainComp:
	if r.assets != nil {
		for {
			select {
			case comp := <-r.assets:
				processed = true
				if comp.Generation != r.assetGen || r.docAssets == nil || r.docAssets.gen != comp.Generation {
					continue
				}
				if r.docAssets.inFlight > 0 {
					r.docAssets.inFlight--
				}
				var targetPage *ownframe.Page
				if !r.asyncLayout {
					targetPage = r.page
				}
				reload, redraw := r.docAssets.apply(targetPage, comp)
				if reload {
					r.docAssets.pendingReload = true
				}
				if redraw {
					r.docAssets.pendingRedraw = true
				}
			default:
				goto done
			}
		}
	}
done:
	if r.page == nil || r.docAssets == nil {
		return processed
	}
	if !r.docAssets.pendingReload && !r.docAssets.pendingRedraw {
		return processed
	}
	if r.docAssets.layoutBusy {
		return processed
	}
	now := time.Now()
	if r.assetDebounce > 0 && r.docAssets.inFlight > 0 && !r.docAssets.lastFlush.IsZero() && now.Sub(r.docAssets.lastFlush) < r.assetDebounce {
		return processed
	}
	needHTMLReload := r.docAssets.pendingReload
	needRedraw := r.docAssets.pendingRedraw
	r.docAssets.pendingReload = false
	r.docAssets.pendingRedraw = false
	r.docAssets.lastFlush = now

	if r.asyncLayout {
		r.startAsyncAssetLayout()
		return true
	}

	if needHTMLReload {
		html := r.docAssets.currentHTML()
		if len(html) <= ownframe.MaxSourceSize {
			if err := render.UpdateDocument(r.ctx, r.page, html); err == nil && pageReady(r.page) {
				r.docAssets.lastGoodHTML = html
				r.lastLayoutErr = ""
				r.refreshPageLayout()
			} else {
				if err != nil {
					r.lastLayoutErr = err.Error()
				}
				if !pageReady(r.page) && r.docAssets.lastGoodHTML != "" {
					// Restore the last valid display if a stylesheet update invalidated it.
					_ = render.UpdateDocument(r.ctx, r.page, r.docAssets.lastGoodHTML)
					r.refreshPageLayout()
				}
			}
		} else {
			r.lastLayoutErr = "assembled HTML + CSS exceeds renderer source limit"
		}
	} else if needRedraw {
		if err := r.page.Redraw(r.ctx); err == nil && pageReady(r.page) {
			r.refreshPageLayout()
		} else if err != nil {
			r.lastLayoutErr = err.Error()
		}
	}
	return true
}

func (r *reader) startAsyncAssetLayout() {
	d := r.docAssets
	if d == nil {
		return
	}
	if r.layoutResults == nil {
		r.layoutResults = make(chan assetLayoutResult, 4)
	}
	html := d.currentHTML()
	if len(html) > ownframe.MaxSourceSize {
		r.lastLayoutErr = "assembled HTML + CSS exceeds renderer source limit"
		return
	}
	d.layoutBusy = true
	images := maps.Clone(d.images)
	ctx := d.ctx
	gen := d.gen
	w, h, devTools := r.width, r.height, r.devTools
	out := r.layoutResults
	go func() {
		// The result is always sent, so a failed layout never leaves it busy.
		page, layoutErr, err := prepareAssetPage(ctx, html, images, w, h, devTools)
		select {
		case out <- assetLayoutResult{gen: gen, html: html, page: page, layoutErr: layoutErr, err: err}:
		case <-ctx.Done():
		}
	}()
}

func prepareAssetPage(ctx context.Context, html string, images map[string]render.VerifiedImage, w, h int, devTools bool) (page *ownframe.Page, layoutErr string, err error) {
	defer resource.Recover("page layout", &err)
	page, layoutErr, err = preparePage(ctx, html, w, h, devTools)
	if err == nil {
		render.RegisterDataImages(page, html)
		for src, img := range images {
			render.ApplyImage(page, src, img)
		}
		if redrawErr := page.Redraw(ctx); redrawErr != nil {
			layoutErr = redrawErr.Error()
			err = redrawErr
		}
	}
	return page, layoutErr, err
}

func (r *reader) refreshPageLayout() {
	if !pageReady(r.page) {
		return
	}
	r.links, r.fixedFills = targets(r.page)
	if r.focused >= len(r.links) {
		r.focused = -1
	}
	r.setScroll(r.scroll)
	r.dirty = true
}

// normalizeCSSURLs rewrites non-@import url(...) references in css to their
// resolved absolute URLs relative to base (preserving @import rules for
// StylesheetSlots.Complete) and returns any font URLs referenced by the sheet.
func normalizeCSSURLs(css string, base *url.URL) (string, []*url.URL) {
	info := resource.ParseCSS(css, base)
	if len(info.URLs) == 0 {
		return css, nil
	}

	var (
		fonts []*url.URL
		b     strings.Builder
		pos   int
	)
	b.Grow(len(css))
	for _, ref := range info.URLs {
		if ref.Start < pos {
			continue
		}
		b.WriteString(css[pos:ref.Start])
		if ref.URL != nil && (ref.URL.Scheme == "http" || ref.URL.Scheme == "https") {
			b.WriteString(`url("`)
			b.WriteString(ref.URL.String())
			b.WriteString(`")`)
			if isFontURL(ref.URL) || inFontFaceRule(css, ref.Start) {
				fonts = append(fonts, ref.URL)
			}
		} else {
			b.WriteString(`url("")`)
		}
		pos = ref.End
	}
	b.WriteString(css[pos:])
	return b.String(), fonts
}

func isFontURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".woff2", ".woff", ".ttf", ".otf":
		return true
	default:
		return false
	}
}

func inFontFaceRule(css string, offset int) bool {
	if offset <= 0 || offset > len(css) {
		return false
	}
	// Walk backwards from offset to find the innermost unclosed '{'.
	depth := 0
	openIdx := -1
	for i := offset - 1; i >= 0; i-- {
		switch css[i] {
		case '}':
			depth++
		case '{':
			if depth == 0 {
				openIdx = i
				goto found
			}
			depth--
		}
	}
found:
	if openIdx < 0 {
		return false
	}
	prefix := strings.TrimSpace(css[:openIdx])
	return len(prefix) >= len("@font-face") &&
		strings.EqualFold(prefix[len(prefix)-len("@font-face"):], "@font-face")
}

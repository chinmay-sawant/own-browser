// Package render presents literal HTML through OwnFrame.
package render

import (
	"context"
	"strings"

	"github.com/chinmay-sawant/ownframe"
)

// DefaultTheme is the baseline theme applied to OwnFrame pages.
// Blinkless uses the light branch of light-dark(); matching default text to it
// keeps pages legible. Neutralizing background-attachment: fixed and CSS mask
// properties prevents isolated page styles (such as Wikipedia's PNG checkerboard
// or Vector 2022 data-URI icon masks) from disqualifying the entire document
// from OwnFrame's vector display-list path and falling back to the 64MP software
// bitmap rasterizer.
const DefaultTheme = "html {color-scheme: only light !important; min-height: 100vh}\n" +
	"*, *::before, *::after {background-attachment: scroll !important; mask: none !important; mask-image: none !important; -webkit-mask: none !important; -webkit-mask-image: none !important}\n" +
	`:where(button:not([class^="ob-"])) {display: inline-flex; align-items: center; justify-content: center; box-sizing: border-box}`

// StrictReplayTheme strips additional CSS features that can force OwnFrame onto
// the software bitmap rasterizer (unsupported filters, non-separable blend modes,
// clip-path shapes, and large transformed layers).
const StrictReplayTheme = DefaultTheme + "\n" +
	"*, *::before, *::after {filter: none !important; mix-blend-mode: normal !important; clip-path: none !important; isolation: auto !important; transform: none !important}"

// New creates the initial desktop page and lays it out before the window opens.
func New(ctx context.Context, source string) (*ownframe.Page, error) {
	return NewSize(ctx, source, 960, 640)
}

// NewSize lays out an independent candidate before the shell commits navigation.
func NewSize(ctx context.Context, source string, width, height int) (*ownframe.Page, error) {
	return NewSizeWithOptions(ctx, source, width, height)
}

// NewSizeWithOptions lays out an independent candidate with optional OwnFrame
// configuration such as ownframe.WithPerf(true) for developer diagnostics.
func NewSizeWithOptions(ctx context.Context, source string, width, height int, opts ...ownframe.Option) (*ownframe.Page, error) {
	source = normalizeHTML(source)
	newPage := func(theme string) (*ownframe.Page, error) {
		page, err := ownframe.NewWithOptions(ownframe.Config{
			Title:       "Own Browser",
			HTML:        source,
			StaticHTML:  true,
			Width:       width,
			Height:      height,
			RetainState: true,
			Theme:       theme,
		}, opts...)
		if err != nil {
			return nil, err
		}
		if err := page.Redraw(ctx); err != nil {
			return nil, err
		}
		return page, nil
	}
	page, err := newPage(DefaultTheme)
	if err != nil && strings.Contains(err.Error(), "bitmap:") {
		if strictPage, strictErr := newPage(StrictReplayTheme); strictErr == nil {
			return strictPage, nil
		}
	}
	return page, err
}

// Load adds another literal document to the page's history.
func Load(ctx context.Context, page *ownframe.Page, source string) error {
	return page.Load(ctx, normalizeHTML(source), ownframe.LoadOptions{StaticHTML: true})
}

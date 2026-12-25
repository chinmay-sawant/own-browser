// Package render presents literal HTML through OwnFrame.
package render

import (
	"context"

	"github.com/chinmay-sawant/ownframe"
)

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
	page, err := ownframe.NewWithOptions(ownframe.Config{
		Title:       "Own Browser",
		HTML:        source,
		StaticHTML:  true,
		Width:       width,
		Height:      height,
		RetainState: true,
		// Blinkless uses the light branch of light-dark(). Match default text to it.
		Theme: "html {color-scheme: only light !important; min-height: 100vh}",
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := page.Redraw(ctx); err != nil {
		return nil, err
	}
	return page, nil
}

// Load adds another literal document to the page's history.
func Load(ctx context.Context, page *ownframe.Page, source string) error {
	return page.Load(ctx, source, ownframe.LoadOptions{StaticHTML: true})
}

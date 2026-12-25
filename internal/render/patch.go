package render

import (
	"context"
	"errors"
	"fmt"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/ownframe"
)

// PatchOutcome reports whether an incremental patch applied directly or fell
// back to a full document rebuild.
type PatchOutcome uint8

const (
	// PatchApplied indicates OwnFrame patched the retained tree in place.
	PatchApplied PatchOutcome = iota + 1
	// PatchRebuilt indicates OwnFrame refused the patch and the fallback
	// rebuild synchronized the page from the authoritative document.
	PatchRebuilt
)

// String returns a human-readable label for o.
func (o PatchOutcome) String() string {
	switch o {
	case PatchApplied:
		return "applied"
	case PatchRebuilt:
		return "rebuilt"
	default:
		return fmt.Sprintf("PatchOutcome(%d)", uint8(o))
	}
}

// ErrPatchRefused is OwnFrame's refusal sentinel for incremental element patches.
var ErrPatchRefused = ownframe.ErrPatchRefused

func isPatchRefused(err error) bool {
	return errors.Is(err, ErrPatchRefused)
}

// TextPatcher applies incremental text edits to an OwnFrame page and falls back
// to Rebuild whenever OwnFrame refuses the patch.
type TextPatcher struct {
	Page    *ownframe.Page
	Rebuild func(context.Context) error
	PatchFn func(context.Context, string, ownframe.ElementEdit) error
}

// ApplyText updates element id's text content, falling back to Rebuild on patch
// refusal. An empty text string still passes a non-nil pointer so OwnFrame
// clears existing children.
func (p *TextPatcher) ApplyText(ctx context.Context, id, text string) (PatchOutcome, error) {
	if p == nil {
		return 0, errors.New("render: nil text patcher")
	}

	patchFn := p.PatchFn
	if patchFn == nil {
		patchFn = func(ctx context.Context, id string, edit ownframe.ElementEdit) error {
			return p.Page.PatchElement(ctx, id, edit)
		}
	}

	edit := ownframe.ElementEdit{Text: &text}
	err := patchFn(ctx, id, edit)
	switch {
	case err == nil:
		return PatchApplied, nil
	case isPatchRefused(err):
		if p.Rebuild == nil {
			return 0, fmt.Errorf("patch %s refused without rebuild handler: %w", id, err)
		}
		if rerr := p.Rebuild(ctx); rerr != nil {
			return 0, fmt.Errorf("rebuild after patch %s refusal: %w", id, rerr)
		}
		return PatchRebuilt, nil
	default:
		return 0, fmt.Errorf("patch %s: %w", id, err)
	}
}

// ApplyPatches applies a batch of element patches to page, falling back to
// rebuild when OwnFrame refuses the batch.
func ApplyPatches(
	ctx context.Context,
	page *ownframe.Page,
	patches []ownframe.ElementPatch,
	rebuild func(context.Context) error,
) (PatchOutcome, error) {
	err := page.PatchElements(ctx, patches)
	switch {
	case err == nil:
		return PatchApplied, nil
	case isPatchRefused(err):
		if rebuild == nil {
			return 0, fmt.Errorf("patch elements refused without rebuild handler: %w", err)
		}
		if rerr := rebuild(ctx); rerr != nil {
			return 0, fmt.Errorf("rebuild after patch elements refusal: %w", rerr)
		}
		return PatchRebuilt, nil
	default:
		return 0, fmt.Errorf("patch elements: %w", err)
	}
}

// SyncDocument serializes the authoritative document tree to literal HTML and
// replaces the current static document on page without adding a history entry.
func SyncDocument(ctx context.Context, page *ownframe.Page, doc *document.Document) error {
	if doc == nil {
		return errors.New("render: nil document")
	}
	return UpdateDocument(ctx, page, doc.SerializeHTML())
}

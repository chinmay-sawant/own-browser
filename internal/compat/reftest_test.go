package compat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeSolidImage(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func TestCompareImages(t *testing.T) {
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	blue := color.NRGBA{R: 0, G: 0, B: 255, A: 255}
	magenta := color.NRGBA{R: 255, G: 0, B: 255, A: 255}

	t.Run("identical images yield zero diff", func(t *testing.T) {
		a := makeSolidImage(20, 10, white)
		b := makeSolidImage(20, 10, white)

		diff := CompareImages(a, b)
		if diff.DimensionMismatch {
			t.Fatal("expected DimensionMismatch=false")
		}
		if diff.TotalPixels != 200 {
			t.Fatalf("TotalPixels = %d, want 200", diff.TotalPixels)
		}
		if diff.MismatchedPixels != 0 {
			t.Fatalf("MismatchedPixels = %d, want 0", diff.MismatchedPixels)
		}
		if diff.DiffPct != 0 {
			t.Fatalf("DiffPct = %v, want 0", diff.DiffPct)
		}
		if diff.RMSE != 0 {
			t.Fatalf("RMSE = %v, want 0", diff.RMSE)
		}
		if len(diff.DiffPNG) == 0 {
			t.Fatal("expected non-empty DiffPNG")
		}
		decoded, err := png.Decode(bytes.NewReader(diff.DiffPNG))
		if err != nil {
			t.Fatalf("decode DiffPNG: %v", err)
		}
		if decoded.Bounds().Dx() != 20 || decoded.Bounds().Dy() != 10 {
			t.Fatalf("DiffPNG bounds = %v, want 20x10", decoded.Bounds())
		}

		outPath := filepath.Join(t.TempDir(), "diff.png")
		if err := diff.WriteDiffPNG(outPath); err != nil {
			t.Fatalf("WriteDiffPNG: %v", err)
		}
		if info, err := os.Stat(outPath); err != nil || info.Size() == 0 {
			t.Fatalf("expected written diff PNG, err=%v", err)
		}
	})

	t.Run("colored region yields exact diff percentage and magenta highlight", func(t *testing.T) {
		ref := makeSolidImage(10, 10, white)
		act := makeSolidImage(10, 10, white)
		// Recolor a 5x5 quadrant (25 of 100 pixels = 25.0%).
		for y := 0; y < 5; y++ {
			for x := 0; x < 5; x++ {
				act.SetNRGBA(x, y, blue)
			}
		}

		diff := CompareImages(ref, act)
		if diff.DimensionMismatch {
			t.Fatal("expected DimensionMismatch=false")
		}
		if diff.MismatchedPixels != 25 {
			t.Fatalf("MismatchedPixels = %d, want 25", diff.MismatchedPixels)
		}
		if math.Abs(diff.DiffPct-25.0) > 1e-9 {
			t.Fatalf("DiffPct = %.6f, want 25.0", diff.DiffPct)
		}
		// Each differing pixel has dR=255, dG=255, dB=0 => sumSq per pixel = 2 * 255^2.
		wantRMSE := math.Sqrt(float64(25*2*255*255) / float64(100*3))
		if math.Abs(diff.RMSE-wantRMSE) > 1e-6 {
			t.Fatalf("RMSE = %.6f, want %.6f", diff.RMSE, wantRMSE)
		}
		if got := diff.DiffImage.NRGBAAt(2, 2); got != magenta {
			t.Fatalf("differing pixel (2,2) = %v, want magenta %v", got, magenta)
		}
		if got := diff.DiffImage.NRGBAAt(8, 8); got == magenta {
			t.Fatalf("matching pixel (8,8) should not be magenta")
		}
	})

	t.Run("within per-channel tolerance counts as matching", func(t *testing.T) {
		ref := makeSolidImage(10, 10, color.NRGBA{R: 100, G: 100, B: 100, A: 255})
		act := makeSolidImage(10, 10, color.NRGBA{R: 105, G: 96, B: 104, A: 255})

		diff := CompareImages(ref, act)
		if diff.MismatchedPixels != 0 || diff.DiffPct != 0 {
			t.Fatalf("expected 0 mismatched within tolerance %d, got %d (%.2f%%)",
				DefaultChannelTolerance, diff.MismatchedPixels, diff.DiffPct)
		}
		if diff.RMSE <= 0 {
			t.Fatalf("expected positive RMSE for subtle channel delta, got %v", diff.RMSE)
		}
	})

	t.Run("mismatched dimensions flagged and union pixels compared", func(t *testing.T) {
		ref := makeSolidImage(10, 10, white)
		act := makeSolidImage(20, 10, white)

		diff := CompareImages(ref, act)
		if !diff.DimensionMismatch {
			t.Fatal("expected DimensionMismatch=true")
		}
		if diff.TotalPixels != 200 {
			t.Fatalf("TotalPixels = %d, want 200", diff.TotalPixels)
		}
		if diff.MismatchedPixels != 100 {
			t.Fatalf("MismatchedPixels = %d, want 100", diff.MismatchedPixels)
		}
		if math.Abs(diff.DiffPct-50.0) > 1e-9 {
			t.Fatalf("DiffPct = %.6f, want 50.0", diff.DiffPct)
		}
		if diff.DiffImage.Bounds().Dx() != 20 || diff.DiffImage.Bounds().Dy() != 10 {
			t.Fatalf("DiffImage bounds = %v, want 20x10", diff.DiffImage.Bounds())
		}
		if got := diff.DiffImage.NRGBAAt(15, 5); got != magenta {
			t.Fatalf("out-of-bounds pixel (15,5) = %v, want magenta", got)
		}
	})
}

func TestRenderOwnBrowserReftestFixtures(t *testing.T) {
	reftestDir := filepath.Join("..", "..", "testdata", "wpt", "reftests")

	fixtures := []struct {
		name         string
		expectedText []string
	}{
		{
			name:         "infobox-table.html",
			expectedText: []string{"Own Browser Engine", "Blinkless", "Skialess", "Architecture"},
		},
		{
			name:         "flex-navbar.html",
			expectedText: []string{"OwnFrame", "Docs", "Get Started", "Flexbox Navigation Bar"},
		},
		{
			name:         "grid-docs.html",
			expectedText: []string{"Overview", "Two-Column Grid Documentation", "render.NewSize"},
		},
		{
			name:         "typography-cards.html",
			expectedText: []string{"Layout Engine", "Visual Diffing", "Checklist", "P10.03"},
		},
		{
			name:         "sticky-sections.html",
			expectedText: []string{"Navigation", "Process", "Visual Verification"},
		},
	}

	viewports := [][2]int{
		{960, 640},
		{1280, 720},
	}

	ctx := context.Background()
	for _, vp := range viewports {
		w, h := vp[0], vp[1]
		for _, fx := range fixtures {
			t.Run(fx.name+"_"+viewportLabel(w, h), func(t *testing.T) {
				raw, err := os.ReadFile(filepath.Join(reftestDir, fx.name))
				if err != nil {
					t.Fatalf("read fixture: %v", err)
				}
				res, err := RenderOwnBrowser(ctx, string(raw), w, h)
				if err != nil {
					t.Fatalf("RenderOwnBrowser(%s, %dx%d): %v", fx.name, w, h, err)
				}
				if len(res.PNG) == 0 {
					t.Fatal("expected non-empty PNG bytes")
				}
				bounds := res.Image.Bounds()
				if bounds.Dx() != w || bounds.Dy() != h {
					t.Fatalf("rendered image size = %dx%d, want %dx%d", bounds.Dx(), bounds.Dy(), w, h)
				}
				if res.Summary.BoxCount == 0 {
					t.Fatalf("expected non-zero layout boxes for %s", fx.name)
				}
				if res.Summary.TextOpCount == 0 {
					t.Fatalf("expected non-zero text display ops for %s", fx.name)
				}
				joined := strings.Join(res.Summary.Texts, " ")
				for _, want := range fx.expectedText {
					if !strings.Contains(joined, want) {
						t.Errorf("display text for %s missing %q (got %d text ops)", fx.name, want, res.Summary.TextOpCount)
					}
				}
			})
		}
	}
}

func viewportLabel(w, h int) string {
	return fmt.Sprintf("%dx%d", w, h)
}

func TestRunVisualRefTestsWithReferenceBrowser(t *testing.T) {
	reftestDir := filepath.Join("..", "..", "testdata", "wpt", "reftests")
	ctx := context.Background()

	report, err := RunVisualRefTests(ctx, reftestDir, 960, 640)
	if err != nil {
		t.Fatalf("RunVisualRefTests: %v", err)
	}
	if len(report.Results) != 5 {
		t.Fatalf("expected 5 fixture results, got %d", len(report.Results))
	}

	rawJSON, err := report.MarshalJSONIndent()
	if err != nil {
		t.Fatalf("MarshalJSONIndent: %v", err)
	}
	var roundTrip VisualRefTestReport
	if err := json.Unmarshal(rawJSON, &roundTrip); err != nil {
		t.Fatalf("unmarshal visual report JSON: %v", err)
	}

	if !report.ReferenceAvailable {
		t.Logf("Reference browser unavailable/blocked in sandbox (non-fatal): %s", report.ReferenceError)
		for _, r := range report.Results {
			if r.Status == VisualStatusError {
				t.Errorf("fixture %s errored: %s", r.Fixture, r.Detail)
			}
		}
		return
	}

	t.Logf("Reference browser: %s", report.ReferenceBrowser)
	for _, r := range report.Results {
		if r.Status == VisualStatusError {
			t.Errorf("fixture %s errored: %s", r.Fixture, r.Detail)
			continue
		}
		if r.TotalPixels != 960*640 {
			t.Errorf("fixture %s TotalPixels = %d, want %d", r.Fixture, r.TotalPixels, 960*640)
		}
		if len(r.DiffPNG) == 0 {
			t.Errorf("fixture %s produced empty DiffPNG", r.Fixture)
		}
		t.Logf("  %-24s status=%-10s rmse=%6.2f diff=%5.2f%% boxes=%d text_ops=%d",
			r.Fixture, r.Status, r.RMSE, r.DiffPct, r.OwnSummary.BoxCount, r.OwnSummary.TextOpCount)
	}
}

func TestRenderChromeMissingFile(t *testing.T) {
	_, err := RenderChrome(context.Background(), filepath.Join(t.TempDir(), "does-not-exist.html"), 320, 240)
	if err == nil {
		t.Fatal("expected error for missing HTML file")
	}
	if errors.Is(err, ErrNoReferenceBrowser) {
		t.Logf("reference browser unavailable: %v", err)
	}
}

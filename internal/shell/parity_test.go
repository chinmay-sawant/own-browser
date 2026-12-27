package shell

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/compat"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/ownframe"
	"github.com/chinmay-sawant/skialess/bitmap"
)

// TestLiveURLParity captures a 1280x720 content viewport of OWNBROWSER_PARITY_URL
// through the real browserHost pipeline (including external CSS/images/fonts)
// and compares it against OWNBROWSER_PARITY_REF_PNG when set.
func TestLiveURLParity(t *testing.T) {
	targetURL := os.Getenv("OWNBROWSER_PARITY_URL")
	if targetURL == "" {
		t.Skip("set OWNBROWSER_PARITY_URL to run live visual parity check")
	}
	outDir := os.Getenv("OWNBROWSER_PARITY_OUT")
	if outDir == "" {
		outDir = t.TempDir()
	}
	const viewW, viewH = 1280, 720
	winH := viewH + contentTop

	h := newBrowserHost(t.Context(), RunOptions{})
	h.assetDebounce = 25 * time.Millisecond
	t.Cleanup(h.close)

	page, err := ownframe.NewWithOptions(ownframe.Config{
		Title:       "Own Browser",
		HTML:        h.composeHTML("", ""),
		StaticHTML:  true,
		Width:       viewW,
		Height:      winH,
		RetainState: true,
		Theme:       render.DefaultTheme,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.page = page

	h.submit(targetURL)
	select {
	case res := <-h.results:
		h.finish(t.Context(), res)
	case <-time.After(25 * time.Second):
		t.Fatal("timed out loading target URL")
	}
	if h.message != "" {
		t.Fatalf("navigation error: %s", h.message)
	}

	// Drain subresources (CSS, images, fonts) until settled or timeout.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		h.drainAssets(t.Context())
		if h.docAssets == nil || (h.docAssets.inFlight == 0 && !h.docAssets.layoutBusy && !h.docAssets.pendingRedraw && !h.docAssets.pendingReload) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.drainAssets(t.Context())

	var fullImg image.Image
	if disp := page.Probe().Display(); disp != nil {
		var perr error
		fullImg, perr = bitmap.PaintRegion(disp, image.Rect(0, 0, viewW, winH), 1.0)
		if perr != nil {
			t.Fatalf("PaintRegion: %v", perr)
		}
		var b bytes.Buffer
		if err := png.Encode(&b, fullImg); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outDir, "ownbrowser-window.png"), b.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	} else {
		fullPNG := page.Probe().PNGWithContext(t.Context())
		if len(fullPNG) == 0 {
			fullPNG = page.Probe().PNG()
		}
		if err := os.WriteFile(filepath.Join(outDir, "ownbrowser-window.png"), fullPNG, 0644); err != nil {
			t.Fatal(err)
		}
		var derr error
		fullImg, derr = png.Decode(bytes.NewReader(fullPNG))
		if derr != nil {
			t.Fatal(derr)
		}
	}

	// Crop the 1280x720 content viewport below the 82px browser chrome.
	cropped := image.NewRGBA(image.Rect(0, 0, viewW, viewH))
	draw.Draw(cropped, cropped.Bounds(), fullImg, image.Pt(0, contentTop), draw.Src)
	var cropBuf bytes.Buffer
	if err := png.Encode(&cropBuf, cropped); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "ownbrowser-png.png"), cropBuf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}

	pathKind := "PathList"
	if page.Probe().Display() == nil {
		pathKind = "PathBitmap"
	}
	inFlight := 0
	if h.docAssets != nil {
		inFlight = h.docAssets.inFlight
	}
	t.Logf("rendered %s via %s (inFlight=%d, window=%dx%d, content=%dx%d)",
		targetURL, pathKind, inFlight, fullImg.Bounds().Dx(), fullImg.Bounds().Dy(), viewW, viewH)

	if refPath := os.Getenv("OWNBROWSER_PARITY_REF_PNG"); refPath != "" {
		refBytes, err := os.ReadFile(refPath)
		if err != nil {
			t.Fatalf("read ref PNG: %v", err)
		}
		refImg, err := png.Decode(bytes.NewReader(refBytes))
		if err != nil {
			t.Fatalf("decode ref PNG: %v", err)
		}
		diff := compat.CompareImages(refImg, cropped)
		if err := os.WriteFile(filepath.Join(outDir, "diff-png.png"), diff.DiffPNG, 0644); err != nil {
			t.Fatal(err)
		}
		t.Logf("PARITY vs Chrome: diff=%.2f%% (%d/%d pixels) rmse=%.2f tolerance=%d",
			diff.DiffPct, diff.MismatchedPixels, diff.TotalPixels, diff.RMSE, diff.Tolerance)
	}
}

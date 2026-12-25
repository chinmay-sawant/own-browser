package render

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image/png"
	"strings"
	"testing"

	"github.com/chinmay-sawant/own-browser/internal/resource"
)

func TestVerifyImageSVG(t *testing.T) {
	t.Run("rasterizes shapes, paths, arcs, transforms, and viewBox", func(t *testing.T) {
		svg := `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="32" viewBox="0 0 64 32">
			<rect x="2" y="2" width="20" height="20" rx="4" fill="#3366cc"/>
			<circle cx="44" cy="16" r="10" fill="#16803c" opacity="0.9"/>
			<path d="M8 26 L24 26 A6 6 0 0136 26 Q42 20 56 26 Z" fill="#b42318"/>
			<g transform="translate(4, 2) scale(1, 1)">
				<line x1="0" y1="0" x2="10" y2="10" stroke="#202122" stroke-width="2"/>
			</g>
		</svg>`

		verified, err := VerifyImage([]byte(svg), DefaultImageLimits)
		if err != nil {
			t.Fatalf("VerifyImage(SVG) failed: %v", err)
		}
		if verified.Format != "svg" {
			t.Fatalf("Format = %q, want svg", verified.Format)
		}
		if verified.Width != 64 || verified.Height != 32 {
			t.Fatalf("dimensions = %dx%d, want 64x32", verified.Width, verified.Height)
		}

		img, err := png.Decode(bytes.NewReader(verified.Bytes))
		if err != nil {
			t.Fatalf("rasterized SVG is not valid PNG: %v", err)
		}
		if img.Bounds().Dx() != 64 || img.Bounds().Dy() != 32 {
			t.Fatalf("decoded PNG bounds = %v, want 64x32", img.Bounds())
		}

		// Verify colored pixels were actually painted (rect at (10,10) is blue, circle at (44,16) is green).
		r1, g1, b1, a1 := img.At(10, 10).RGBA()
		if a1 == 0 || b1 <= r1 {
			t.Fatalf("expected blue rect pixel at (10,10), got rgba=(%d,%d,%d,%d)", r1>>8, g1>>8, b1>>8, a1>>8)
		}
		r2, g2, b2, a2 := img.At(44, 16).RGBA()
		if a2 == 0 || g2 <= r2 {
			t.Fatalf("expected green circle pixel at (44,16), got rgba=(%d,%d,%d,%d)", r2>>8, g2>>8, b2>>8, a2>>8)
		}
	})

	t.Run("sanitizes scripts and event handlers before rasterization", func(t *testing.T) {
		svg := `<?xml version="1.0" encoding="UTF-8"?>
		<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" onload="alert(1)">
			<script>alert('xss')</script>
			<foreignObject width="24" height="24"><body>evil</body></foreignObject>
			<polygon points="12,2 22,22 2,22" fill="#202122"/>
		</svg>`

		verified, err := VerifyImage([]byte(svg), DefaultImageLimits)
		if err != nil {
			t.Fatalf("VerifyImage(unsafe SVG) failed: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(verified.Bytes))
		if err != nil {
			t.Fatalf("decode rasterized PNG: %v", err)
		}
		_, _, _, a := img.At(12, 16).RGBA()
		if a == 0 {
			t.Fatal("expected triangle pixel to be opaque at (12,16)")
		}
	})

	t.Run("clamps oversized SVG dimensions to 2048 cap", func(t *testing.T) {
		svg := `<svg xmlns="http://www.w3.org/2000/svg" width="10000" height="5000" viewBox="0 0 100 50">
			<rect x="0" y="0" width="100" height="50" fill="#111"/>
		</svg>`

		verified, err := VerifyImage([]byte(svg), DefaultImageLimits)
		if err != nil {
			t.Fatalf("VerifyImage(huge SVG) failed: %v", err)
		}
		if verified.Width > resource.DefaultMaxSVGDim || verified.Height > resource.DefaultMaxSVGDim {
			t.Fatalf("dimensions %dx%d exceed %d cap", verified.Width, verified.Height, resource.DefaultMaxSVGDim)
		}
		if verified.Width != 2048 || verified.Height != 1024 {
			t.Fatalf("dimensions = %dx%d, want 2048x1024 (aspect ratio preserved)", verified.Width, verified.Height)
		}
	})

	t.Run("rejects malformed SVG", func(t *testing.T) {
		_, err := VerifyImage([]byte(`<svg><rect width="10"`), DefaultImageLimits)
		if !errors.Is(err, ErrImageDecode) {
			t.Fatalf("err = %v, want ErrImageDecode", err)
		}
	})

	t.Run("renders rasterized SVG img on OwnFrame display list", func(t *testing.T) {
		svg := `<svg xmlns="http://www.w3.org/2000/svg" width="80" height="24" viewBox="0 0 80 24">
			<rect width="80" height="24" fill="#202122"/>
		</svg>`
		verified, err := VerifyImage([]byte(svg), DefaultImageLimits)
		if err != nil {
			t.Fatalf("VerifyImage(SVG): %v", err)
		}
		src := "https://upload.wikimedia.org/wikipedia/commons/wordmark.svg"
		doc := `<!doctype html><html><body><img src="` + src + `" width="80" height="24" alt="Wikipedia"></body></html>`

		page, err := NewSize(t.Context(), doc, 320, 120)
		if err != nil {
			t.Fatalf("NewSize: %v", err)
		}
		ApplyImage(page, src, verified)
		if err := page.Redraw(t.Context()); err != nil {
			t.Fatalf("Redraw after ApplyImage(SVG): %v", err)
		}
		if page.Probe().Display() == nil {
			t.Fatal("expected vector Display() after applying rasterized SVG image")
		}
	})

	t.Run("data URI PNG from rasterized SVG renders on vector display list", func(t *testing.T) {
		svg := `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="20" viewBox="0 0 20 20"><circle cx="10" cy="10" r="8" fill="#202122"/></svg>`
		pngBytes, _, _, err := resource.RasterizeSVG([]byte(svg), resource.SVGRasterOptions{MinDimension: 32})
		if err != nil {
			t.Fatalf("RasterizeSVG: %v", err)
		}
		uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
		if !strings.HasPrefix(uri, "data:image/png;base64,") {
			t.Fatal("missing data URI prefix")
		}
		doc := `<!doctype html><html><body><img src="` + uri + `" width="20" height="20"></body></html>`
		page, err := NewSize(t.Context(), doc, 200, 100)
		if err != nil {
			t.Fatalf("NewSize with data URI PNG: %v", err)
		}
		if page.Probe().Display() == nil {
			t.Fatal("expected vector Display() for data:image/png img")
		}
	})
}

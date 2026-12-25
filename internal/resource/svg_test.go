package resource

import (
	"bytes"
	"image/color"
	"image/png"
	"testing"
)

func TestRasterizeSVGPrimitives(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="32" viewBox="0 0 64 32">
		<rect x="2" y="2" width="20" height="20" rx="4" fill="#3366cc"/>
		<circle cx="44" cy="16" r="10" fill="#16803c" opacity="0.9"/>
		<path d="M8 26 L24 26 A6 6 0 0136 26 Q42 20 56 26 Z" fill="#b42318"/>
		<g transform="translate(4, 2) scale(1, 1)">
			<line x1="0" y1="0" x2="10" y2="10" stroke="#202122" stroke-width="2"/>
		</g>
	</svg>`

	pngBytes, w, h, err := RasterizeSVG([]byte(svg), SVGRasterOptions{})
	if err != nil {
		t.Fatalf("RasterizeSVG: %v", err)
	}
	if w != 64 || h != 32 {
		t.Fatalf("got %dx%d, want 64x32", w, h)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	r1, g1, b1, a1 := img.At(10, 10).RGBA()
	r2, g2, b2, a2 := img.At(44, 16).RGBA()
	if a1 == 0 || b1 <= r1 {
		t.Fatalf("expected blue pixel at (10,10), got (%d,%d,%d,%d)", r1>>8, g1>>8, b1>>8, a1>>8)
	}
	if a2 == 0 || g2 <= r2 {
		t.Fatalf("expected green pixel at (44,16), got (%d,%d,%d,%d)", r2>>8, g2>>8, b2>>8, a2>>8)
	}
}

func TestRasterizeSVGOverrideColor(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="20" viewBox="0 0 20 20">
		<circle cx="10" cy="10" r="8" fill="#000000"/>
	</svg>`
	tint := color.RGBA{R: 0x33, G: 0x66, B: 0xcc, A: 0xff}
	pngBytes, w, h, err := RasterizeSVG([]byte(svg), SVGRasterOptions{
		MinDimension:  32,
		OverrideColor: &tint,
	})
	if err != nil {
		t.Fatalf("RasterizeSVG: %v", err)
	}
	if w != 32 || h != 32 {
		t.Fatalf("got %dx%d, want 32x32", w, h)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	r, g, b, a := img.At(16, 16).RGBA()
	if r>>8 != 0x33 || g>>8 != 0x66 || b>>8 != 0xcc || a>>8 != 0xff {
		t.Fatalf("center pixel = (%d,%d,%d,%d), want (51,102,204,255)", r>>8, g>>8, b>>8, a>>8)
	}
	_, _, _, cornerA := img.At(0, 0).RGBA()
	if cornerA != 0 {
		t.Fatalf("corner pixel alpha = %d, want 0 (transparent)", cornerA>>8)
	}
}

func TestSVGGradientFillFallsBackToFirstStop(t *testing.T) {
	src := `<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"><defs><linearGradient id="g"><stop offset="0" stop-color="#ff0000"/></linearGradient></defs><path fill="url(#g)" d="M0 0h8v8H0z"/></svg>`
	out, _, _, err := RasterizeSVG([]byte(src), SVGRasterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, a := img.At(4, 4).RGBA(); r != 0xffff || a != 0xffff {
		t.Fatalf("gradient shape not painted: r=%x a=%x", r, a)
	}
}

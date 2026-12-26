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

func TestRasterizeSVGAlphaMask(t *testing.T) {
	// Mirrors Figma-exported icons such as go.dev's arrow-forward.svg.
	svg := `<svg width="16" height="16" viewBox="0 0 16 16" fill="none" xmlns="http://www.w3.org/2000/svg">
<mask id="mask0" mask-type="alpha" maskUnits="userSpaceOnUse" x="5" y="2" width="7" height="12">
<path d="M5.06 12.3934L6 13.3334L11.3333 8.00002L6 2.66669L5.06 3.60669L9.44666 8.00002" fill="white"/>
</mask>
<g mask="url(#mask0)">
<rect width="16" height="16" fill="#5F6368"/>
</g>
</svg>`

	out, w, h, err := RasterizeSVG([]byte(svg), SVGRasterOptions{})
	if err != nil {
		t.Fatalf("RasterizeSVG: %v", err)
	}
	if w != 16 || h != 16 {
		t.Fatalf("got %dx%d, want 16x16", w, h)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	// Corner outside the chevron path must be transparent (not a solid grey square).
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Fatalf("corner (0,0) alpha = %d, want 0 (masked out)", a>>8)
	}
	if _, _, _, a := img.At(15, 15).RGBA(); a != 0 {
		t.Fatalf("corner (15,15) alpha = %d, want 0 (masked out)", a>>8)
	}
	// Pixel on the chevron apex (10, 8) must be painted with #5F6368.
	r, g, b, a := img.At(10, 8).RGBA()
	if a == 0 {
		t.Fatalf("chevron pixel (10,8) is transparent, want #5F6368")
	}
	if r>>8 == 0 || g>>8 == 0 || b>>8 == 0 {
		t.Fatalf("chevron pixel (10,8) = (%d,%d,%d,%d), want grey", r>>8, g>>8, b>>8, a>>8)
	}
}

func TestRasterizeSVGLuminanceMask(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="20" viewBox="0 0 20 20">
		<mask id="m">
			<rect x="0" y="0" width="10" height="20" fill="white"/>
			<rect x="10" y="0" width="10" height="20" fill="black"/>
		</mask>
		<g mask="url(#m)">
			<rect x="0" y="0" width="20" height="20" fill="#ff0000"/>
		</g>
	</svg>`
	out, _, _, err := RasterizeSVG([]byte(svg), SVGRasterOptions{})
	if err != nil {
		t.Fatalf("RasterizeSVG: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if r, _, _, a := img.At(5, 10).RGBA(); r>>8 != 0xff || a>>8 != 0xff {
		t.Fatalf("white-masked pixel (5,10) = (%d,%d), want opaque red", r>>8, a>>8)
	}
	if _, _, _, a := img.At(15, 10).RGBA(); a != 0 {
		t.Fatalf("black-masked pixel (15,10) alpha = %d, want 0", a>>8)
	}
}

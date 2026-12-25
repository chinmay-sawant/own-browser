package render

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"testing"

	"github.com/chinmay-sawant/ownframe"
)

func makeSolidPNG(t *testing.T, width, height int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode %dx%d PNG: %v", width, height, err)
	}
	return buf.Bytes()
}

func makeIHDROnlyPNG(width, height uint32) []byte {
	var buf bytes.Buffer
	// PNG file signature.
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	// IHDR chunk length (13 bytes).
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], 13)
	buf.Write(lenBuf[:])
	// IHDR chunk type + data.
	var ihdr [17]byte
	copy(ihdr[0:4], "IHDR")
	binary.BigEndian.PutUint32(ihdr[4:8], width)
	binary.BigEndian.PutUint32(ihdr[8:12], height)
	ihdr[12] = 8 // bit depth
	ihdr[13] = 6 // color type RGBA
	ihdr[14] = 0 // compression
	ihdr[15] = 0 // filter
	ihdr[16] = 0 // interlace
	buf.Write(ihdr[:])
	// IHDR CRC32.
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(ihdr[:]))
	buf.Write(crcBuf[:])
	return buf.Bytes()
}

func TestVerifyImage(t *testing.T) {
	green := color.RGBA{R: 0x16, G: 0x80, B: 0x3c, A: 0xff}
	validPNG := makeSolidPNG(t, 32, 32, green)

	t.Run("valid 32x32 green PNG", func(t *testing.T) {
		input := bytes.Clone(validPNG)
		verified, err := VerifyImage(input, DefaultImageLimits)
		if err != nil {
			t.Fatalf("VerifyImage valid PNG: %v", err)
		}
		if verified.Width != 32 || verified.Height != 32 || verified.Format != "png" {
			t.Fatalf("got %dx%d %q, want 32x32 png", verified.Width, verified.Height, verified.Format)
		}
		if !bytes.Equal(verified.Bytes, validPNG) {
			t.Fatal("verified bytes differ from input")
		}
		// Mutating input must not affect the cloned bytes.
		input[0] ^= 0xff
		if verified.Bytes[0] == input[0] {
			t.Fatal("VerifiedImage.Bytes aliases caller slice")
		}
	})

	t.Run("corrupt bytes and HTML disguised as PNG", func(t *testing.T) {
		cases := []struct {
			name string
			data []byte
		}{
			{"html", []byte("<!doctype html><h1>Not an image</h1>")},
			{"truncated png", validPNG[:len(validPNG)/2]},
			{"empty", nil},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := VerifyImage(tc.data, DefaultImageLimits)
				if !errors.Is(err, ErrImageDecode) {
					t.Fatalf("VerifyImage(%s) err = %v, want ErrImageDecode", tc.name, err)
				}
			})
		}
	})

	t.Run("oversized byte payload", func(t *testing.T) {
		limits := DefaultImageLimits
		limits.MaxBytes = int64(len(validPNG) - 1)
		_, err := VerifyImage(validPNG, limits)
		if !errors.Is(err, ErrImageTooLarge) {
			t.Fatalf("VerifyImage oversized err = %v, want ErrImageTooLarge", err)
		}
	})

	t.Run("huge IHDR dimensions rejected before decode", func(t *testing.T) {
		cases := []struct {
			name   string
			w, h   uint32
			limits ImageLimits
		}{
			{"exceeds MaxWidth", 5000, 16, DefaultImageLimits},
			{"exceeds MaxHeight", 16, 5000, DefaultImageLimits},
			{"exceeds MaxPixels", 4096, 4096, ImageLimits{MaxBytes: 4 << 20, MaxWidth: 4096, MaxHeight: 4096, MaxPixels: 1 << 20}},
			{"bomb 100000x100000", 100000, 100000, DefaultImageLimits},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				payload := makeIHDROnlyPNG(tc.w, tc.h)
				_, err := VerifyImage(payload, tc.limits)
				if !errors.Is(err, ErrImageDimensions) {
					t.Fatalf("VerifyImage(%s) err = %v, want ErrImageDimensions", tc.name, err)
				}
			})
		}
	})
}

func fixtureCHTML(slots []string, reserved bool) string {
	var b strings.Builder
	b.WriteString("<!doctype html>\n")
	for _, css := range slots {
		if css == "" {
			continue
		}
		b.WriteString("<style>")
		b.WriteString(css)
		b.WriteString("</style>\n")
	}
	b.WriteString(`<p id="label">Chapter list</p>` + "\n")
	if reserved {
		b.WriteString(`<img src="tile.png" width="32" height="32" alt="Green tile">` + "\n")
		b.WriteString(`<img src="tile.png" width="32" height="32" alt="Second tile">` + "\n")
	} else {
		b.WriteString(`<img src="tile.png" alt="Green tile">` + "\n")
		b.WriteString(`<img src="tile.png" alt="Second tile">` + "\n")
	}
	b.WriteString(`<p><a id="below" href="/notes/index.html">Notes</a></p>` + "\n")
	return b.String()
}

func displayLinkRect(t *testing.T, page *ownframe.Page, uri string) image.Rectangle {
	t.Helper()
	display := page.Probe().Display()
	if display == nil {
		t.Fatal("expected vector display")
	}
	if display.PointsPerPixel <= 0 {
		t.Fatalf("invalid display scale %g", display.PointsPerPixel)
	}
	px := func(pt float64) int { return int(math.Round(pt / display.PointsPerPixel)) }
	for _, op := range display.Ops {
		if op.LinkURI() == uri {
			return image.Rect(px(op.X), px(op.Y), px(op.X+op.W), px(op.Y+op.H))
		}
	}
	t.Fatalf("link %q not found in display ops", uri)
	return image.Rectangle{}
}

func displayImageRects(t *testing.T, page *ownframe.Page) []image.Rectangle {
	t.Helper()
	display := page.Probe().Display()
	if display == nil {
		t.Fatal("expected vector display")
	}
	if display.PointsPerPixel <= 0 {
		t.Fatalf("invalid display scale %g", display.PointsPerPixel)
	}
	px := func(pt float64) int { return int(math.Round(pt / display.PointsPerPixel)) }
	var rects []image.Rectangle
	for _, op := range display.Ops {
		if data, _, _ := op.ImageBytes(); len(data) > 0 {
			rects = append(rects, image.Rect(px(op.X), px(op.Y), px(op.X+op.W), px(op.Y+op.H)))
		}
	}
	return rects
}

func displayTextColor(t *testing.T, page *ownframe.Page, needle string) color.RGBA {
	t.Helper()
	display := page.Probe().Display()
	if display == nil {
		t.Fatal("expected vector display")
	}
	for _, op := range display.Ops {
		if op.Kind == ownframe.DisplayOpText && strings.Contains(op.Text, needle) {
			alpha := op.Alpha
			if alpha == 0 {
				alpha = 1
			}
			return color.RGBA{
				R: uint8(math.Round(op.R * 255)),
				G: uint8(math.Round(op.G * 255)),
				B: uint8(math.Round(op.B * 255)),
				A: uint8(math.Round(alpha * 255)),
			}
		}
	}
	t.Fatalf("text containing %q not found in display ops", needle)
	return color.RGBA{}
}

func decodePagePNG(t *testing.T, page *ownframe.Page) ([]byte, image.Image) {
	t.Helper()
	raw := page.Probe().PNG()
	if len(raw) == 0 {
		t.Fatal("page.Probe().PNG() returned empty bytes")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode page PNG: %v", err)
	}
	return raw, img
}

func sampleRGBA(img image.Image, pt image.Point) color.RGBA {
	return color.RGBAModel.Convert(img.At(pt.X, pt.Y)).(color.RGBA)
}

func rectCenter(r image.Rectangle) image.Point {
	return image.Pt(r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/2)
}

func TestFixtureCReservedAndOrdered(t *testing.T) {
	ctx := t.Context()
	const (
		firstCSS  = `#label { color: #b42318; }`
		secondCSS = `#label { color: #175cd3; }`
	)
	wantBlue := color.RGBA{R: 0x17, G: 0x5c, B: 0xd3, A: 0xff}
	wantGreen := color.RGBA{R: 0x16, G: 0x80, B: 0x3c, A: 0xff}

	// Start with Fixture C markup before any subresources arrive.
	slots := make([]string, 2)
	page, err := NewSize(ctx, fixtureCHTML(slots, true), 960, 640)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Reversed arrival: second.css arrives first (slot 1).
	slots[1] = secondCSS
	if err := UpdateDocument(ctx, page, fixtureCHTML(slots, true)); err != nil {
		t.Fatal(err)
	}
	linkBeforeImage := displayLinkRect(t, page, "/notes/index.html")

	// 2. tile.png arrives next.
	tilePNG := makeSolidPNG(t, 32, 32, wantGreen)
	verified, err := VerifyImage(tilePNG, DefaultImageLimits)
	if err != nil {
		t.Fatal(err)
	}
	ApplyImage(page, "tile.png", verified)
	if err := page.Redraw(ctx); err != nil {
		t.Fatal(err)
	}
	linkAfterImage := displayLinkRect(t, page, "/notes/index.html")
	if linkAfterImage != linkBeforeImage {
		t.Fatalf("reserved #below link moved after tile.png arrived: before=%v after=%v", linkBeforeImage, linkAfterImage)
	}

	// 3. first.css arrives last and is placed in slot 0 before second.css.
	slots[0] = firstCSS
	if err := UpdateDocument(ctx, page, fixtureCHTML(slots, true)); err != nil {
		t.Fatal(err)
	}
	linkFinal := displayLinkRect(t, page, "/notes/index.html")
	if linkFinal != linkBeforeImage {
		t.Fatalf("reserved #below link moved after first.css arrived: before=%v final=%v", linkBeforeImage, linkFinal)
	}

	// Verify #label painted color is #175cd3 blue (not #b42318 red).
	labelColor := displayTextColor(t, page, "Chapter")
	if labelColor != wantBlue {
		t.Fatalf("#label color = #%02x%02x%02x (a=%d), want #%02x%02x%02x",
			labelColor.R, labelColor.G, labelColor.B, labelColor.A,
			wantBlue.R, wantBlue.G, wantBlue.B)
	}

	// Verify both 32x32 image boxes paint #16803c green at their centers.
	imgRects := displayImageRects(t, page)
	if len(imgRects) != 2 {
		t.Fatalf("expected 2 image ops, got %d (%v)", len(imgRects), imgRects)
	}
	finalPNG, decoded := decodePagePNG(t, page)
	var samples []color.RGBA
	for i, r := range imgRects {
		if r.Dx() != 32 || r.Dy() != 32 {
			t.Fatalf("image[%d] rect = %v (%dx%d), want 32x32", i, r, r.Dx(), r.Dy())
		}
		center := rectCenter(r)
		got := sampleRGBA(decoded, center)
		samples = append(samples, got)
		if got != wantGreen {
			t.Fatalf("image[%d] center %v color = #%02x%02x%02x, want #%02x%02x%02x",
				i, center, got.R, got.G, got.B, wantGreen.R, wantGreen.G, wantGreen.B)
		}
	}

	// Compare against a fresh render with all resources present upfront (P03.13).
	fresh, err := NewSize(ctx, fixtureCHTML([]string{firstCSS, secondCSS}, true), 960, 640)
	if err != nil {
		t.Fatal(err)
	}
	ApplyImage(fresh, "tile.png", verified)
	if err := fresh.Redraw(ctx); err != nil {
		t.Fatal(err)
	}
	freshPNG, _ := decodePagePNG(t, fresh)
	if !bytes.Equal(finalPNG, freshPNG) {
		t.Fatalf("reversed-arrival final PNG (%d bytes) differs from fresh render (%d bytes)", len(finalPNG), len(freshPNG))
	}

	t.Logf("label=#%02x%02x%02x link_before=%v link_after=%v link_final=%v tiles=%v samples=[#%02x%02x%02x, #%02x%02x%02x] png_bytes=%d",
		labelColor.R, labelColor.G, labelColor.B,
		linkBeforeImage, linkAfterImage, linkFinal,
		imgRects,
		samples[0].R, samples[0].G, samples[0].B,
		samples[1].R, samples[1].G, samples[1].B,
		len(finalPNG))
}

func TestFixtureCTallImageRelayout(t *testing.T) {
	ctx := t.Context()
	slots := []string{
		`#label { color: #b42318; }`,
		`#label { color: #175cd3; }`,
	}
	page, err := NewSize(ctx, fixtureCHTML(slots, false), 960, 640)
	if err != nil {
		t.Fatal(err)
	}

	before := displayLinkRect(t, page, "/notes/index.html")
	oldCenter := rectCenter(before)

	tallGreen := makeSolidPNG(t, 32, 240, color.RGBA{R: 0x16, G: 0x80, B: 0x3c, A: 0xff})
	verified, err := VerifyImage(tallGreen, DefaultImageLimits)
	if err != nil {
		t.Fatal(err)
	}
	ApplyImage(page, "tile.png", verified)
	if err := page.Redraw(ctx); err != nil {
		t.Fatal(err)
	}

	after := displayLinkRect(t, page, "/notes/index.html")
	newCenter := rectCenter(after)
	shiftY := after.Min.Y - before.Min.Y
	if shiftY < 200 {
		t.Fatalf("expected #below link to shift down >= 200px, got %dpx (before=%v after=%v)", shiftY, before, after)
	}
	if oldCenter.In(after) {
		t.Fatalf("old link center %v still lies inside new link rect %v", oldCenter, after)
	}
	if !newCenter.In(after) {
		t.Fatalf("new link center %v is not inside new link rect %v", newCenter, after)
	}

	t.Logf("tall_relayout link_before=%v old_center=%v link_after=%v new_center=%v shift_y=%d",
		before, oldCenter, after, newCenter, shiftY)
}

func TestSameRelativeImageDifferentBases(t *testing.T) {
	ctx := t.Context()
	const html = `<!doctype html>
<p>Base image test</p>
<img src="tile.png" width="32" height="32" alt="Tile">`

	green := color.RGBA{R: 0x16, G: 0x80, B: 0x3c, A: 0xff}
	blue := color.RGBA{R: 0x17, G: 0x5c, B: 0xd3, A: 0xff}

	// Simulate two documents at https://a.test/a/index.html and https://a.test/b/index.html
	// both referencing relative "tile.png" resolved to distinct image payloads.
	byResolvedURL := map[string]VerifiedImage{}
	var err error
	if byResolvedURL["https://a.test/a/tile.png"], err = VerifyImage(makeSolidPNG(t, 32, 32, green), DefaultImageLimits); err != nil {
		t.Fatal(err)
	}
	if byResolvedURL["https://a.test/b/tile.png"], err = VerifyImage(makeSolidPNG(t, 32, 32, blue), DefaultImageLimits); err != nil {
		t.Fatal(err)
	}

	renderBase := func(resolvedURL string) color.RGBA {
		t.Helper()
		page, err := NewSize(ctx, html, 320, 240)
		if err != nil {
			t.Fatal(err)
		}
		ApplyImage(page, "tile.png", byResolvedURL[resolvedURL])
		if err := page.Redraw(ctx); err != nil {
			t.Fatal(err)
		}
		rects := displayImageRects(t, page)
		if len(rects) != 1 {
			t.Fatalf("%s: expected 1 image op, got %d", resolvedURL, len(rects))
		}
		_, decoded := decodePagePNG(t, page)
		return sampleRGBA(decoded, rectCenter(rects[0]))
	}

	gotA := renderBase("https://a.test/a/tile.png")
	gotB := renderBase("https://a.test/b/tile.png")
	if gotA != green {
		t.Fatalf("/a/index.html tile.png painted #%02x%02x%02x, want #%02x%02x%02x",
			gotA.R, gotA.G, gotA.B, green.R, green.G, green.B)
	}
	if gotB != blue {
		t.Fatalf("/b/index.html tile.png painted #%02x%02x%02x, want #%02x%02x%02x",
			gotB.R, gotB.G, gotB.B, blue.R, blue.G, blue.B)
	}
	if gotA == gotB {
		t.Fatalf("expected distinct painted colors for /a/tile.png and /b/tile.png, both got %v", gotA)
	}

	t.Logf("base_a=#%02x%02x%02x base_b=#%02x%02x%02x", gotA.R, gotA.G, gotA.B, gotB.R, gotB.G, gotB.B)
}

package render

import (
	"bytes"
	"encoding/base64"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/chinmay-sawant/ownframe"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

// goMonoSubsetWOFF2Base64 is a 1,208-byte WOFF2 subset of Go Mono
// (golang.org/x/image/font/gofont/gomono, BSD-3-Clause) containing the glyphs
// for "iM Chapterlist" so ownframe@v0.0.17's inline @font-face WOFF2 path can
// be probed offline with deterministic monospace metrics.
const goMonoSubsetWOFF2Base64 = "" +
	"d09GMgABAAAAAAS4AAsAAAAAB+AAAARtAAICjwAAAAAAAAAAAAAAAAAAAAAAAAAABmAAdBEICodo" +
	"hjwBNgIkAxwLHAAEIAWDDAcgG1kGAJ4D7s4iBApodck0jCP9O05ZFMHz337tvvkzKyKYJvdExBOJ" +
	"0FwTJNFQINII2aQRCY1DW6b/TnubrbfGngsiPCcVw2ITz+Wlok72H01gu99gugssEJ+EGEjM5X84" +
	"wPxfUy9aD7jtTugQY9GJsyo69eNvK90b2EAHFE0DxJk7yvGTihfbbPh+DSz9IG0YMOfGByDpBrBe" +
	"mE6MUTab09C0AlwABpFw0qrOyZADe6vsRK+uO83F5Ad7BVhABIqMWTWm3mkIRVMgBkM2Nr4CQtIv" +
	"JCgPEt+mnbDfpDEjhvTrS4BKkH/5YbxcJgXgB2kCyB0AoNf0oVDIC8kpZDL2OmYOa5daJIlZVlnC" +
	"uzpNo/fRyrEHeo0jJNfofZ2G4bukipF7WOMYJm6nS7wL2JIeLocbj7jtrnmdxbmxFmqgkXIvNjJa" +
	"dauOfCU9xoBWjk+ipqJgnSaXDO953dNrHAO+oHI51qyVBrI1iiHuJR3x6i+JXy32meobn3jdcdLu" +
	"Eb/Ny2I49H52MUSbXXesf9zbYJON4St+TJje45vDG/MjGoEHTroKNS+BQtk9CI5TQtfzY6g79Up5" +
	"53EW636fQSovoDt0F6yPPDriYN2i66h7q3vEa7mVF49er9mFNY7FC6nXi/atmLg2eU0mGryAI66c" +
	"ehhBhrYPhL7EEe4OznY/F/GSZPb8zkP1IDms2yxoZ7LqL8nk7a+XMxgJyR9IxnUztdV7VaLz/mLA" +
	"dyuWWnf3pzBTtnYeb2Y2bw1jzk1f5fYHWZbAh2/TPh6jRlKjxg/WwSATXY2GnyyfTJ+2XYc7wcD6" +
	"i+rt3qRcVR+/53VvZ11ER69HRkj/Ovs7+r8ec/A0DPdwD/wzsEUZzASbpwioNyzBqBOxvBjfTJrC" +
	"rSpRBaNOIZPHLUgcAUHXUk1CjYp2RgzXMH1/ff0F4m7YNHMhTelMTrNv51DEMKAiXW/GMYpmEaFq" +
	"pIOS/oOBEN6Gqqjn1KJ4f/YG+TS7hd36zr5monryXVKLZUetOX2WLCAL/svuT3X8AEYvhgfXwb8J" +
	"6PLFOxR+tG8mjZAXxjiqTAYl4QfBbbsTtNx/hlb/cS5aIuVYX/FbcGWQ6fHysJ3P9ibYQ8u9Bb4d" +
	"RacTHJnCa36XfGddyDEJ0ZJhZbIy5elr0H3CppiL47HUWMoOsXmdudU5q4W6Bauxb98zBUt0AAAE" +
	"UOpwJzx2OtOg/VfLwAHAO4UPAPB9dVAEQG6j2oPjGwA4UQAI2A9DFIAch9Hqv9QnfHipu8RKF2hx" +
	"tz4pHNUycxDAK4WsBuAPB9mZhCLaCWzCnBN8bMIKP+Iseo1YtR5nGPTysDY8UkYMgtA2YnxcPFI4" +
	"R7mc4Lx58uIPl0MFXHT4dbYCBAXcWjgyQoFCbBI4iiK53LnDRSlQALduIiDWVrKJybHlfUMCAo6B" +
	"UISwGRuXTIFsYq86LZOboOBVdqzB+w+wUJDgy01ZwD1v7ikETkqKI5uMFIGHr+gW7OW8uAvkzoeT" +
	"DzedEwWA3Ae13ws="

func goMonoSubsetWOFF2(t *testing.T) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(goMonoSubsetWOFF2Base64)
	if err != nil {
		t.Fatalf("decode embedded woff2 fixture: %v", err)
	}
	return raw
}

func TestVerifyFont(t *testing.T) {
	t.Run("oversized rejected", func(t *testing.T) {
		oversized := make([]byte, 128)
		copy(oversized, "wOF2")
		_, err := VerifyFont(oversized, 64)
		if !errors.Is(err, ErrFontTooLarge) {
			t.Fatalf("VerifyFont(oversized) err = %v, want ErrFontTooLarge", err)
		}

		aboveDefault := make([]byte, MaxFontBytes+1)
		copy(aboveDefault, "wOF2")
		_, err = VerifyFont(aboveDefault, 0)
		if !errors.Is(err, ErrFontTooLarge) {
			t.Fatalf("VerifyFont(above MaxFontBytes) err = %v, want ErrFontTooLarge", err)
		}
	})

	t.Run("html and unknown bytes rejected", func(t *testing.T) {
		cases := []struct {
			name string
			data []byte
		}{
			{"empty", nil},
			{"short", []byte("wOF")},
			{"html", []byte("<!doctype html><html><body>404 Not Found</body></html>")},
			{"random", []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04}},
		}
		for _, tc := range cases {
			_, err := VerifyFont(tc.data, MaxFontBytes)
			if !errors.Is(err, ErrFontFormat) {
				t.Errorf("%s: VerifyFont err = %v, want ErrFontFormat", tc.name, err)
			}
		}
	})

	t.Run("corrupt containers rejected", func(t *testing.T) {
		cases := []struct {
			name string
			data []byte
		}{
			{"truncated ttf", []byte("\x00\x01\x00\x00corrupt-ttf-body")},
			{"corrupt otf", []byte("OTTOcorrupt-otf-body")},
			{"corrupt woff2", []byte("wOF2corrupt-woff2-body-bytes")},
			{"truncated woff1", []byte("wOFF\x00\x01\x00\x00short")},
		}
		for _, tc := range cases {
			_, err := VerifyFont(tc.data, MaxFontBytes)
			if !errors.Is(err, ErrFontInvalid) {
				t.Errorf("%s: VerifyFont err = %v, want ErrFontInvalid", tc.name, err)
			}
		}
	})

	t.Run("valid gofont ttf accepted and cloned", func(t *testing.T) {
		for name, raw := range map[string][]byte{
			"goregular": goregular.TTF,
			"gomono":    gomono.TTF,
		} {
			input := bytes.Clone(raw)
			got, err := VerifyFont(input, MaxFontBytes)
			if err != nil {
				t.Fatalf("%s: VerifyFont failed: %v", name, err)
			}
			if got.Format != FontTTF {
				t.Fatalf("%s: format = %q, want %q", name, got.Format, FontTTF)
			}
			if !bytes.Equal(got.Bytes, raw) {
				t.Fatalf("%s: verified bytes differ from input", name)
			}
			input[0] ^= 0xff
			if bytes.Equal(got.Bytes, input) {
				t.Fatalf("%s: VerifiedFont.Bytes aliased caller slice", name)
			}
			if uri, ok := FontDataURI(got); ok || uri != "" {
				t.Fatalf("%s: FontDataURI(TTF) = (%q, %v), want (\"\", false)", name, uri, ok)
			}
		}
	})

	t.Run("valid woff2 accepted and encoded as data URI", func(t *testing.T) {
		woff2 := goMonoSubsetWOFF2(t)
		got, err := VerifyFont(woff2, MaxFontBytes)
		if err != nil {
			t.Fatalf("VerifyFont(woff2) failed: %v", err)
		}
		if got.Format != FontWOFF2 {
			t.Fatalf("format = %q, want %q", got.Format, FontWOFF2)
		}
		uri, ok := FontDataURI(got)
		if !ok || !strings.HasPrefix(uri, "data:font/woff2;base64,") {
			t.Fatalf("FontDataURI(woff2) = (%q, %v), want data:font/woff2;base64,...", uri, ok)
		}
	})
}

func TestFontFallbackOnFailure(t *testing.T) {
	const fontURL = "https://a.test/theme/face.woff2"
	corruptWOFF2 := []byte("wOF2not-valid-brotli-or-sfnt-payload")

	var diag FontDiagnostics
	_, err := VerifyFont(corruptWOFF2, MaxFontBytes)
	if !errors.Is(err, ErrFontInvalid) {
		t.Fatalf("VerifyFont(corruptWOFF2) err = %v, want ErrFontInvalid", err)
	}
	if !diag.RecordRejection(fontURL, err) {
		t.Fatal("first RecordRejection returned false, want true")
	}
	if diag.RecordRejection(fontURL, err) {
		t.Fatal("duplicate RecordRejection returned true, want false")
	}
	if diag.Len() != 1 || !diag.Has(fontURL) {
		t.Fatalf("diagnostics len=%d has=%v, want 1 and true", diag.Len(), diag.Has(fontURL))
	}
	rejections := diag.Rejections()
	if len(rejections) != 1 || rejections[0].URL != fontURL || !errors.Is(rejections[0].Err, ErrFontInvalid) {
		t.Fatalf("unexpected rejections: %+v", rejections)
	}

	// Render a document whose @font-face points to corrupt inline WOFF2 bytes;
	// fallback sans-serif text must remain readable in Display.Ops.
	badDataURI := "data:font/woff2;base64," + base64.StdEncoding.EncodeToString(corruptWOFF2)
	html := `<!doctype html>
<html>
<head>
  <style>
    @font-face {
      font-family: "BrokenFace";
      src: url("` + badDataURI + `") format("woff2");
    }
    body { font-family: "BrokenFace", sans-serif; font-size: 20px; }
  </style>
</head>
<body>
  <p id="label">Chapter list</p>
</body>
</html>`

	page, err := New(t.Context(), html)
	if err != nil {
		t.Fatalf("New with corrupt @font-face failed: %v", err)
	}
	lines := paintedLines(t, page)
	if len(lines) != 1 || lines[0] != "Chapter list" {
		t.Fatalf("fallback painted lines = %q, want [\"Chapter list\"]", lines)
	}

	width, face := measureTextRun(t, page, "Chapter list")
	if width <= 0 {
		t.Fatalf("fallback text width = %g, want > 0", width)
	}
	t.Logf("fallback rendered text=%q width=%.2fpt face=%q rejections=%d", "Chapter list", width, face, diag.Len())
}

func TestFontPublicPathProbe(t *testing.T) {
	verified, err := VerifyFont(goMonoSubsetWOFF2(t), MaxFontBytes)
	if err != nil {
		t.Fatalf("VerifyFont(goMonoSubsetWOFF2): %v", err)
	}
	dataURI, ok := FontDataURI(verified)
	if !ok {
		t.Fatal("FontDataURI(WOFF2) returned false, want true")
	}

	// Confirm the public API gap for raw TTF in ownframe@v0.0.17:
	// FontDataURI returns false because ownframe@v0.0.17 has no Page.SetFont
	// or css.Options.Fetch/FontPaths API and blinkless skips non-WOFF2 data: URIs.
	ttfVerified, err := VerifyFont(gomono.TTF, MaxFontBytes)
	if err != nil {
		t.Fatalf("VerifyFont(gomono.TTF): %v", err)
	}
	if _, ok := FontDataURI(ttfVerified); ok {
		t.Fatal("FontDataURI(TTF) unexpectedly returned true")
	}

	const bodyHTML = `
  <p id="narrow">iiiiii</p>
  <p id="wide">MMMMMM</p>
  <p id="label">Chapter list</p>`

	defaultHTML := `<!doctype html>
<html>
<head>
  <style>
    body { font-family: sans-serif; font-size: 24px; margin: 16px; }
  </style>
</head>
<body>` + bodyHTML + `</body>
</html>`

	woff2HTML := `<!doctype html>
<html>
<head>
  <style>
    @font-face {
      font-family: "GoMonoProbe";
      src: url("` + dataURI + `") format("woff2");
    }
    body { font-family: "GoMonoProbe", sans-serif; font-size: 24px; margin: 16px; }
  </style>
</head>
<body>` + bodyHTML + `</body>
</html>`

	defaultPage, err := New(t.Context(), defaultHTML)
	if err != nil {
		t.Fatalf("New(default): %v", err)
	}
	woff2Page, err := New(t.Context(), woff2HTML)
	if err != nil {
		t.Fatalf("New(woff2): %v", err)
	}

	defNarrowW, defFace := measureTextRun(t, defaultPage, "iiiiii")
	defWideW, _ := measureTextRun(t, defaultPage, "MMMMMM")
	defLabelW, _ := measureTextRun(t, defaultPage, "Chapter list")

	monoNarrowW, monoFace := measureTextRun(t, woff2Page, "iiiiii")
	monoWideW, _ := measureTextRun(t, woff2Page, "MMMMMM")
	monoLabelW, _ := measureTextRun(t, woff2Page, "Chapter list")

	t.Logf("default face=%q: iiiiii=%.2fpt MMMMMM=%.2fpt Chapter_list=%.2fpt", defFace, defNarrowW, defWideW, defLabelW)
	t.Logf("woff2   face=%q: iiiiii=%.2fpt MMMMMM=%.2fpt Chapter_list=%.2fpt", monoFace, monoNarrowW, monoWideW, monoLabelW)

	if monoFace == defFace {
		t.Fatalf("expected @font-face WOFF2 to swap face from %q, still got %q", defFace, monoFace)
	}
	if defWideW <= defNarrowW {
		t.Fatalf("expected default proportional face to measure MMMMMM (%.2fpt) wider than iiiiii (%.2fpt)", defWideW, defNarrowW)
	}
	if math.Abs(monoNarrowW-monoWideW) > 0.5 {
		t.Fatalf("expected monospace WOFF2 face to measure iiiiii (%.2fpt) == MMMMMM (%.2fpt)", monoNarrowW, monoWideW)
	}
	if math.Abs(monoNarrowW-defNarrowW) < 1.0 {
		t.Fatalf("expected iiiiii width to change after swapping to Go Mono WOFF2 (default=%.2fpt, woff2=%.2fpt)", defNarrowW, monoNarrowW)
	}
}

func measureTextRun(t *testing.T, page *ownframe.Page, want string) (widthPt float64, faceName string) {
	t.Helper()
	display := page.Probe().Display()
	if display == nil {
		t.Fatal("expected non-nil Display")
	}

	type lineRun struct {
		text  string
		minX  float64
		maxX  float64
		face  string
		valid bool
	}
	var runs []lineRun
	var baseline float64
	for _, op := range display.Ops {
		if op.Kind != ownframe.DisplayOpText {
			continue
		}
		face := ""
		if op.Font != nil {
			face = op.Font.PostScriptName
		}
		if len(runs) == 0 || op.Y != baseline {
			runs = append(runs, lineRun{
				text:  op.Text,
				minX:  op.X,
				maxX:  op.X + op.W,
				face:  face,
				valid: true,
			})
			baseline = op.Y
		} else {
			cur := &runs[len(runs)-1]
			cur.text += op.Text
			if op.X < cur.minX {
				cur.minX = op.X
			}
			if op.X+op.W > cur.maxX {
				cur.maxX = op.X + op.W
			}
			if cur.face == "" {
				cur.face = face
			}
		}
	}

	for _, run := range runs {
		if run.text == want {
			return run.maxX - run.minX, run.face
		}
	}
	t.Fatalf("text run %q not found in display ops (runs: %+v)", want, runs)
	return 0, ""
}

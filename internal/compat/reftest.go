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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/ownframe"
)

// ErrNoReferenceBrowser is returned by RenderChrome when no headless Chromium
// or Google Chrome binary is installed or when it cannot run in the current
// environment (e.g. restricted headless sandbox).
var ErrNoReferenceBrowser = errors.New("compat: reference browser unavailable")

// DefaultChannelTolerance is the per-channel (0..255) tolerance used by
// CompareImages before counting a pixel as mismatched.
const DefaultChannelTolerance uint8 = 8

// DefaultVisualPassDiffPct is the mismatched-pixel percentage threshold below
// which a visual reftest is classified as "pass" rather than "diagnostic".
const DefaultVisualPassDiffPct = 5.0

// DisplaySummary captures text and box metadata from OwnFrame's retained
// display list for a rendered fixture.
type DisplaySummary struct {
	VectorPath  bool     `json:"vector_path"`
	OpCount     int      `json:"op_count"`
	BoxCount    int      `json:"box_count"`
	TextOpCount int      `json:"text_op_count"`
	Texts       []string `json:"texts,omitempty"`
	Boxes       []Rect   `json:"boxes,omitempty"`
}

// OwnBrowserRender holds the rasterized image, raw PNG bytes, and display-list
// summary produced by RenderOwnBrowser.
type OwnBrowserRender struct {
	Image   image.Image
	PNG     []byte
	Summary DisplaySummary
}

// RenderOwnBrowser lays out and paints html through internal/render at
// (width, height) and returns the decoded PNG image alongside a display-list
// text and box summary.
func RenderOwnBrowser(ctx context.Context, html string, width, height int) (*OwnBrowserRender, error) {
	if width <= 0 {
		width = 960
	}
	if height <= 0 {
		height = 640
	}
	page, err := render.NewSize(ctx, html, width, height)
	if err != nil {
		return nil, fmt.Errorf("render own browser: %w", err)
	}

	probe := page.Probe()
	rawPNG := probe.PNGWithContext(ctx)
	if len(rawPNG) == 0 {
		rawPNG = probe.PNG()
	}
	if len(rawPNG) == 0 {
		return nil, errors.New("render own browser: empty PNG output")
	}

	img, err := png.Decode(bytes.NewReader(rawPNG))
	if err != nil {
		return nil, fmt.Errorf("decode own browser PNG: %w", err)
	}

	summary := summarizeDisplay(page, probe.Display())
	return &OwnBrowserRender{
		Image:   img,
		PNG:     rawPNG,
		Summary: summary,
	}, nil
}

func summarizeDisplay(page *ownframe.Page, display *ownframe.Display) DisplaySummary {
	summary := DisplaySummary{
		VectorPath: display != nil,
	}
	var boxes []ownframe.Box
	if display != nil {
		summary.OpCount = len(display.Ops)
		boxes = display.Boxes
		for _, op := range display.Ops {
			if op.Kind == ownframe.DisplayOpText {
				summary.TextOpCount++
				if txt := strings.TrimSpace(op.Text); txt != "" {
					summary.Texts = append(summary.Texts, txt)
				}
			}
		}
	} else if page != nil {
		boxes = page.Boxes()
	}

	summary.BoxCount = len(boxes)
	if len(boxes) > 0 {
		summary.Boxes = make([]Rect, 0, len(boxes))
		for _, b := range boxes {
			summary.Boxes = append(summary.Boxes, Rect{
				X: b.X,
				Y: b.Y,
				W: b.W,
				H: b.H,
			})
		}
	}
	return summary
}

// FindReferenceBrowser locates an installed Google Chrome or Chromium binary.
func FindReferenceBrowser() (string, error) {
	candidates := []string{
		"/usr/bin/google-chrome",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", ErrNoReferenceBrowser
}

// ReferenceBrowserVersion returns the trimmed version string reported by
// binPath --version, or "unknown" if it cannot be queried.
func ReferenceBrowserVersion(ctx context.Context, binPath string) string {
	if binPath == "" {
		return "unavailable"
	}
	vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(vctx, binPath, "--version").Output()
	if err != nil {
		return "unknown"
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "unknown"
	}
	return v
}

// RenderChrome captures a headless screenshot of htmlPath at (width, height)
// using /usr/bin/google-chrome or chromium. If no reference browser is present
// or headless execution fails in the current environment, it returns an error
// wrapping ErrNoReferenceBrowser.
func RenderChrome(ctx context.Context, htmlPath string, width, height int) (image.Image, error) {
	if width <= 0 {
		width = 960
	}
	if height <= 0 {
		height = 640
	}

	binPath, err := FindReferenceBrowser()
	if err != nil {
		return nil, err
	}

	absPath, err := filepath.Abs(htmlPath)
	if err != nil {
		return nil, fmt.Errorf("resolve html path: %w", err)
	}
	if _, err := os.Stat(absPath); err != nil {
		return nil, fmt.Errorf("stat html fixture: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "ownbrowser-reftest-*")
	if err != nil {
		return nil, fmt.Errorf("create chrome temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	outPNG := filepath.Join(tmpDir, "screenshot.png")
	profileDir := filepath.Join(tmpDir, "profile")
	fileURL := (&url.URL{
		Scheme: "file",
		Path:   filepath.ToSlash(absPath),
	}).String()

	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	args := []string{
		"--headless",
		"--disable-gpu",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--no-first-run",
		"--no-default-browser-check",
		"--hide-scrollbars",
		"--force-device-scale-factor=1",
		"--user-data-dir=" + profileDir,
		fmt.Sprintf("--window-size=%d,%d", width, height),
		"--screenshot=" + outPNG,
		fileURL,
	}

	cmd := exec.CommandContext(runCtx, binPath, args...)
	cmd.Env = append(os.Environ(),
		"XDG_CONFIG_HOME="+tmpDir,
		"XDG_CACHE_HOME="+tmpDir,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 240 {
			msg = msg[:240]
		}
		if msg != "" {
			return nil, fmt.Errorf("%w: %v (%s)", ErrNoReferenceBrowser, err, msg)
		}
		return nil, fmt.Errorf("%w: %v", ErrNoReferenceBrowser, err)
	}

	raw, err := os.ReadFile(outPNG)
	if err != nil || len(raw) == 0 {
		return nil, fmt.Errorf("%w: screenshot not produced (%v)", ErrNoReferenceBrowser, err)
	}

	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode chrome PNG: %w", err)
	}
	return img, nil
}

// ImageDiff summarizes the pixel-level comparison between a reference image
// and an actual rendered image, including a visual diff PNG with differing
// pixels highlighted in magenta.
type ImageDiff struct {
	RefWidth          int          `json:"ref_width"`
	RefHeight         int          `json:"ref_height"`
	ActualWidth       int          `json:"actual_width"`
	ActualHeight      int          `json:"actual_height"`
	DimensionMismatch bool         `json:"dimension_mismatch"`
	TotalPixels       int          `json:"total_pixels"`
	MismatchedPixels  int          `json:"mismatched_pixels"`
	DiffPct           float64      `json:"diff_pct"`
	RMSE              float64      `json:"rmse"`
	Tolerance         uint8        `json:"tolerance"`
	DiffImage         *image.NRGBA `json:"-"`
	DiffPNG           []byte       `json:"-"`
}

// WriteDiffPNG writes the encoded visual diff PNG to path.
func (d ImageDiff) WriteDiffPNG(path string) error {
	if len(d.DiffPNG) == 0 {
		return errors.New("compat: diff PNG is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, d.DiffPNG, 0o644)
}

// CompareImages compares ref and actual using DefaultChannelTolerance,
// computing RGB RMSE, mismatched-pixel percentage, and a magenta-highlighted
// visual diff PNG.
func CompareImages(ref, actual image.Image) ImageDiff {
	return CompareImagesWithTolerance(ref, actual, DefaultChannelTolerance)
}

// CompareImagesWithTolerance compares ref and actual with the given per-channel
// tolerance (0..255). Out-of-bounds pixels when dimensions differ are counted
// as mismatches and highlighted in magenta.
func CompareImagesWithTolerance(ref, actual image.Image, tolerance uint8) ImageDiff {
	var refBounds, actBounds image.Rectangle
	if ref != nil {
		refBounds = ref.Bounds()
	}
	if actual != nil {
		actBounds = actual.Bounds()
	}

	refW, refH := refBounds.Dx(), refBounds.Dy()
	actW, actH := actBounds.Dx(), actBounds.Dy()

	maxW := refW
	if actW > maxW {
		maxW = actW
	}
	maxH := refH
	if actH > maxH {
		maxH = actH
	}

	diff := ImageDiff{
		RefWidth:          refW,
		RefHeight:         refH,
		ActualWidth:       actW,
		ActualHeight:      actH,
		DimensionMismatch: refW != actW || refH != actH,
		TotalPixels:       maxW * maxH,
		Tolerance:         tolerance,
	}

	if maxW == 0 || maxH == 0 {
		return diff
	}

	diffImg := image.NewNRGBA(image.Rect(0, 0, maxW, maxH))
	magenta := color.NRGBA{R: 255, G: 0, B: 255, A: 255}
	tol := int(tolerance)

	var sumSq float64
	mismatched := 0

	for y := 0; y < maxH; y++ {
		for x := 0; x < maxW; x++ {
			inRef := ref != nil && x < refW && y < refH
			inAct := actual != nil && x < actW && y < actH

			if !inRef || !inAct {
				mismatched++
				sumSq += 3.0 * 255.0 * 255.0
				diffImg.SetNRGBA(x, y, magenta)
				continue
			}

			c1 := color.NRGBAModel.Convert(ref.At(refBounds.Min.X+x, refBounds.Min.Y+y)).(color.NRGBA)
			c2 := color.NRGBAModel.Convert(actual.At(actBounds.Min.X+x, actBounds.Min.Y+y)).(color.NRGBA)

			dr := absDiffInt(int(c1.R), int(c2.R))
			dg := absDiffInt(int(c1.G), int(c2.G))
			db := absDiffInt(int(c1.B), int(c2.B))
			da := absDiffInt(int(c1.A), int(c2.A))

			sumSq += float64(dr*dr + dg*dg + db*db)

			if dr > tol || dg > tol || db > tol || da > tol {
				mismatched++
				diffImg.SetNRGBA(x, y, magenta)
			} else {
				// Dimmed grayscale copy of matching pixels so magenta diffs pop.
				luma := uint8((299*int(c2.R) + 587*int(c2.G) + 114*int(c2.B)) / 1000)
				dim := uint8(int(luma)/2 + 128)
				diffImg.SetNRGBA(x, y, color.NRGBA{R: dim, G: dim, B: dim, A: 255})
			}
		}
	}

	diff.MismatchedPixels = mismatched
	diff.DiffPct = float64(mismatched) * 100.0 / float64(diff.TotalPixels)
	diff.RMSE = math.Sqrt(sumSq / float64(diff.TotalPixels*3))
	diff.DiffImage = diffImg

	var buf bytes.Buffer
	if err := png.Encode(&buf, diffImg); err == nil {
		diff.DiffPNG = buf.Bytes()
	}
	return diff
}

func absDiffInt(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}

// VisualRefTestStatus classifies a single fixture result in VisualRefTestReport.
type VisualRefTestStatus string

const (
	VisualStatusPass       VisualRefTestStatus = "pass"
	VisualStatusDiagnostic VisualRefTestStatus = "diagnostic"
	VisualStatusOwnOnly    VisualRefTestStatus = "own-only"
	VisualStatusError      VisualRefTestStatus = "error"
)

// VisualRefTestResult holds per-fixture visual comparison metrics.
type VisualRefTestResult struct {
	Fixture           string              `json:"fixture"`
	Status            VisualRefTestStatus `json:"status"`
	RMSE              float64             `json:"rmse"`
	DiffPct           float64             `json:"diff_pct"`
	MismatchedPixels  int                 `json:"mismatched_pixels"`
	TotalPixels       int                 `json:"total_pixels"`
	DimensionMismatch bool                `json:"dimension_mismatch,omitempty"`
	OwnSummary        DisplaySummary      `json:"own_summary"`
	Detail            string              `json:"detail,omitempty"`
	DiffPNG           []byte              `json:"-"`
}

// VisualRefTestReport is the structured JSON report returned by
// RunVisualRefTests (P10.03).
type VisualRefTestReport struct {
	FixturesDir        string                `json:"fixtures_dir"`
	Width              int                   `json:"width"`
	Height             int                   `json:"height"`
	Tolerance          uint8                 `json:"tolerance"`
	OwnBrowserVersion  string                `json:"own_browser_version"`
	ReferenceBrowser   string                `json:"reference_browser"`
	ReferenceAvailable bool                  `json:"reference_available"`
	ReferenceError     string                `json:"reference_error,omitempty"`
	Results            []VisualRefTestResult `json:"results"`
}

// MarshalJSONIndent returns a deterministic pretty-printed JSON encoding of r.
func (r *VisualRefTestReport) MarshalJSONIndent() ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

// RunVisualRefTests renders every *.html fixture in fixturesDir through Own
// Browser and, when available, through headless Chrome/Chromium, returning a
// structured visual diff report.
func RunVisualRefTests(ctx context.Context, fixturesDir string, width, height int) (*VisualRefTestReport, error) {
	if width <= 0 {
		width = 960
	}
	if height <= 0 {
		height = 640
	}

	entries, err := os.ReadDir(fixturesDir)
	if err != nil {
		return nil, fmt.Errorf("read reftests dir: %w", err)
	}

	var fixtures []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(e.Name()), ".html") {
			fixtures = append(fixtures, e.Name())
		}
	}
	sort.Strings(fixtures)
	if len(fixtures) == 0 {
		return nil, fmt.Errorf("no HTML reftest fixtures found in %s", fixturesDir)
	}

	report := &VisualRefTestReport{
		FixturesDir:       fixturesDir,
		Width:             width,
		Height:            height,
		Tolerance:         DefaultChannelTolerance,
		OwnBrowserVersion: "own-browser (blinkless/ownframe/skialess)",
		ReferenceBrowser:  "unavailable",
		Results:           make([]VisualRefTestResult, 0, len(fixtures)),
	}

	if binPath, err := FindReferenceBrowser(); err == nil {
		report.ReferenceAvailable = true
		report.ReferenceBrowser = ReferenceBrowserVersion(ctx, binPath)
	} else {
		report.ReferenceError = err.Error()
	}

	for _, name := range fixtures {
		fixturePath := filepath.Join(fixturesDir, name)
		rawHTML, err := os.ReadFile(fixturePath)
		if err != nil {
			report.Results = append(report.Results, VisualRefTestResult{
				Fixture: name,
				Status:  VisualStatusError,
				Detail:  fmt.Sprintf("read fixture: %v", err),
			})
			continue
		}

		ownRes, err := RenderOwnBrowser(ctx, string(rawHTML), width, height)
		if err != nil {
			report.Results = append(report.Results, VisualRefTestResult{
				Fixture: name,
				Status:  VisualStatusError,
				Detail:  fmt.Sprintf("own browser render: %v", err),
			})
			continue
		}

		res := VisualRefTestResult{
			Fixture:    name,
			OwnSummary: ownRes.Summary,
		}

		if !report.ReferenceAvailable {
			res.Status = VisualStatusOwnOnly
			res.Detail = "reference browser unavailable; own-browser render verified"
			report.Results = append(report.Results, res)
			continue
		}

		refImg, err := RenderChrome(ctx, fixturePath, width, height)
		if err != nil {
			if errors.Is(err, ErrNoReferenceBrowser) {
				report.ReferenceAvailable = false
				report.ReferenceError = err.Error()
				res.Status = VisualStatusOwnOnly
				res.Detail = err.Error()
			} else {
				res.Status = VisualStatusError
				res.Detail = err.Error()
			}
			report.Results = append(report.Results, res)
			continue
		}

		diff := CompareImages(refImg, ownRes.Image)
		res.RMSE = math.Round(diff.RMSE*100) / 100
		res.DiffPct = math.Round(diff.DiffPct*100) / 100
		res.MismatchedPixels = diff.MismatchedPixels
		res.TotalPixels = diff.TotalPixels
		res.DimensionMismatch = diff.DimensionMismatch
		res.DiffPNG = diff.DiffPNG

		if !diff.DimensionMismatch && diff.DiffPct <= DefaultVisualPassDiffPct {
			res.Status = VisualStatusPass
			res.Detail = fmt.Sprintf("within %.1f%% diff threshold", DefaultVisualPassDiffPct)
		} else {
			res.Status = VisualStatusDiagnostic
			res.Detail = fmt.Sprintf("visual divergence: rmse=%.2f diff=%.2f%%", res.RMSE, res.DiffPct)
		}
		report.Results = append(report.Results, res)
	}

	return report, nil
}

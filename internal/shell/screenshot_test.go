package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/render"
)

// TestCaptureSampleScreenshots renders sample pages through browserHost and
// writes PNG screenshots to OWN_BROWSER_SCREENSHOT_DIR when that env var is set.
// It is skipped during normal `go test` runs.
func TestCaptureSampleScreenshots(t *testing.T) {
	outDir := os.Getenv("OWN_BROWSER_SCREENSHOT_DIR")
	if outDir == "" {
		t.Skip("set OWN_BROWSER_SCREENSHOT_DIR to capture screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}

	pages := []struct {
		name string
		url  string
	}{
		{"demo", "https://a.test/start"},
		{"interactive", "https://a.test/events"},
		{"tasks", "https://a.test/todo/"},
	}
	if extra := os.Getenv("OWN_BROWSER_SCREENSHOT_URLS"); extra != "" {
		for _, pair := range strings.Split(extra, ",") {
			parts := strings.SplitN(strings.TrimSpace(pair), "=", 2)
			if len(parts) == 2 {
				pages = append(pages, struct {
					name string
					url  string
				}{strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])})
			}
		}
	}

	ctx := context.Background()
	page, err := render.NewSize(ctx, "<!doctype html><html><body></body></html>", 1280, 800)
	if err != nil {
		t.Fatalf("render.NewSize: %v", err)
	}
	h := newBrowserHost(ctx, RunOptions{
		SandboxFactory: shellRendererFactory(t),
		WindowControl:  true,
	})
	h.assetDebounce = 50 * time.Millisecond
	defer h.close()
	h.page = page

	for _, tc := range pages {
		t.Run(tc.name, func(t *testing.T) {
			h.submit(tc.url)
			deadline := time.Now().Add(20 * time.Second)
			loaded := false
			for time.Now().Before(deadline) {
				_ = h.onTick(ctx)
				if !h.history.Pending() {
					loaded = true
					if h.docAssets == nil || (h.docAssets.inFlight == 0 && !h.docAssets.pendingReload && !h.docAssets.pendingRedraw) {
						if h.live == nil || h.live.runtime.ScriptsDone() {
							break
						}
					}
				}
				time.Sleep(25 * time.Millisecond)
			}
			// One final tick + flush.
			_ = h.onTick(ctx)
			if len(h.Tab.videos) > 0 {
				end := time.Now().Add(4 * time.Second)
				for time.Now().Before(end) {
					_ = h.onTick(ctx)
					time.Sleep(50 * time.Millisecond)
				}
			}
			if !loaded {
				t.Logf("%s: timed out waiting for load (msg=%q)", tc.name, h.message)
			}

			disp := page.Probe().Display()
			boxes, ops := 0, 0
			if disp != nil {
				boxes = len(disp.Boxes)
				ops = len(disp.Ops)
			}
			imgCount := 0
			cssLen := len(h.pageCSS)
			if h.docAssets != nil {
				imgCount = len(h.docAssets.images)
			}
			t.Logf("%s (%s): loaded=%v live=%v display=%v boxes=%d ops=%d css=%dB images=%d videos=%d msg=%q",
				tc.name, tc.url, loaded, h.live != nil, disp != nil, boxes, ops, cssLen, imgCount, len(h.Tab.videos), h.message)
			for k, slot := range h.Tab.videos {
				if slot != nil && slot.player != nil {
					s := slot.player.Snapshot()
					appended := 0
					audioAppended := 0
					if slot.stream != nil {
						slot.stream.mu.Lock()
						appended = slot.stream.appendedBytes
						slot.stream.mu.Unlock()
					}
					if slot.audioStream != nil {
						slot.audioStream.mu.Lock()
						audioAppended = slot.audioStream.appendedBytes
						slot.audioStream.mu.Unlock()
					}
					t.Logf("  video[%s]: seq=%d appended=%dB audioAppended=%dB playing=%v err=%q", k, s.FrameSeq, appended, audioAppended, s.Playing, s.Err)
				}
			}
			if h.live != nil {
				if entries := h.live.runtime.Console().Entries(); len(entries) > 0 {
					t.Logf("%s console: %v", tc.name, entries)
				}
			}

			png := page.Probe().PNGWithContext(ctx)
			if len(png) == 0 {
				t.Fatalf("PNGWithContext(%s): empty PNG", tc.name)
			}
			dst := filepath.Join(outDir, tc.name+".png")
			if err := os.WriteFile(dst, png, 0o644); err != nil {
				t.Fatalf("write %s: %v", dst, err)
			}
			if tc.name == "demo" {
				// Capture a second screenshot with the URL bar focused and SelectAll active (Ctrl+L / Ctrl+A).
				_ = h.onKeyDown(ctx, "ctrl+l")
				if selPNG := page.Probe().PNGWithContext(ctx); len(selPNG) > 0 {
					_ = os.WriteFile(filepath.Join(outDir, "urlbar-selected.png"), selPNG, 0o644)
				}
			}
		})
	}
}

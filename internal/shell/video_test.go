package shell

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/media"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/render"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

func generateTestMP4(t *testing.T) string {
	t.Helper()
	if !media.Available() {
		t.Skip("ffmpeg not available")
	}
	outPath := filepath.Join(t.TempDir(), "clip.mp4")
	cmd := exec.Command("ffmpeg",
		"-y",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=160x120:rate=15",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-movflags", "+faststart",
		outPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate clip failed: %v\n%s", err, string(out))
	}
	return outPath
}

func TestShellVideoPlaybackAndControls(t *testing.T) {
	t.Setenv("http_proxy", "")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("HTTPS_PROXY", "")

	mp4Path := generateTestMP4(t)
	mp4Bytes, err := os.ReadFile(mp4Path)
	if err != nil {
		t.Fatalf("read clip.mp4: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/clip.mp4" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "clip.mp4", time.Unix(0, 0), bytes.NewReader(mp4Bytes))
	}))
	defer srv.Close()

	ctx := t.Context()
	h := newBrowserHost(ctx, RunOptions{
		DisableSandbox:       true,
		DisableRemoteScripts: true,
		DisableAudio:         true,
	})
	t.Cleanup(h.close)

	page, err := ownframe.NewWithOptions(ownframe.Config{
		Title:       "Own Browser",
		HTML:        h.composeHTML("", ""),
		StaticHTML:  true,
		Width:       960,
		Height:      640,
		RetainState: true,
		Theme:       render.DefaultTheme,
	})
	if err != nil {
		t.Fatalf("ownframe.NewWithOptions: %v", err)
	}
	h.page = page
	page.Handle(h.handlers())

	pageURL, err := url.Parse(srv.URL + "/watch")
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	videoHTML := `<!doctype html><html><body>` +
		`<div id="ob-video-wrap-0" class="ob-video-wrap">` +
		`<img id="ob-video-img-0" class="ob-video-frame" src="ob-video-0" width="160" height="120">` +
		`<div class="ob-video-bar">` +
		`<button id="ob-video-toggle-0" class="ob-video-btn" type="button">Play</button>` +
		`<button id="ob-video-back-0" class="ob-video-btn" type="button">-10s</button>` +
		`<button id="ob-video-fwd-0" class="ob-video-btn" type="button">+10s</button>` +
		`<button id="ob-video-mute-0" class="ob-video-btn" type="button">Mute</button>` +
		`<span id="ob-video-time-0" class="ob-video-time">0:00 / 0:00</span>` +
		`</div></div></body></html>`

	entry := navigation.Entry{
		URL:    pageURL,
		Base:   pageURL,
		Title:  "Video Test",
		HTML:   videoHTML,
		Status: 200,
		Videos: []navigation.VideoSpec{
			{
				ID:       "ob-video-0",
				Index:    0,
				SrcURL:   srv.URL + "/clip.mp4",
				Width:    160,
				Height:   120,
				Controls: true,
				Autoplay: true,
				Loop:     true,
			},
		},
	}

	genBefore := page.Probe().Generation()
	h.showEntry(ctx, entry, resource.Discovery{})

	slot := h.Tab.videos["ob-video-0"]
	if slot == nil || slot.player == nil {
		t.Fatal("expected ob-video-0 player to be started on active tab")
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if err := h.onTick(ctx); err != nil {
			t.Fatalf("onTick: %v", err)
		}
		if slot.lastSeq > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	snap := slot.player.Snapshot()
	if slot.lastSeq == 0 || snap.FrameSeq == 0 {
		t.Fatalf("expected video frames to decode and push to page (lastSeq=%d snap.FrameSeq=%d err=%q)", slot.lastSeq, snap.FrameSeq, snap.Err)
	}
	if len(snap.Frame) < 2 || snap.Frame[0] != 0xFF || snap.Frame[1] != 0xD8 {
		t.Fatalf("expected valid JPEG frame (SOI 0xFF 0xD8), got %d bytes", len(snap.Frame))
	}
	if page.Probe().Display() == nil {
		t.Fatal("expected non-nil display after pushing video frame")
	}
	if page.Probe().Generation() <= genBefore {
		t.Fatalf("expected page generation to advance after video frame update (%d <= %d)", page.Probe().Generation(), genBefore)
	}
	if png := page.Probe().PNG(); len(png) == 0 {
		t.Fatal("expected non-empty PNG from Probe() after video frame render")
	}

	// Verify Play/Pause toggle via toggle button.
	if !snap.Playing || slot.lastToggleText != "Pause" {
		t.Fatalf("expected autoplay video to be playing with Pause label, got playing=%v label=%q", snap.Playing, slot.lastToggleText)
	}
	if !h.handleVideoClick(ctx, "ob-video-toggle-0") {
		t.Fatal("handleVideoClick(ob-video-toggle-0) returned false")
	}
	if snap = slot.player.Snapshot(); snap.Playing || slot.lastToggleText != "Play" {
		t.Fatalf("expected video to pause after toggle click, got playing=%v label=%q", snap.Playing, slot.lastToggleText)
	}

	// Verify clicking the video image itself resumes playback.
	if !h.handleVideoClick(ctx, "ob-video-img-0") {
		t.Fatal("handleVideoClick(ob-video-img-0) returned false")
	}
	if snap = slot.player.Snapshot(); !snap.Playing || slot.lastToggleText != "Pause" {
		t.Fatalf("expected video to resume after image click, got playing=%v label=%q", snap.Playing, slot.lastToggleText)
	}

	// Verify Mute/Unmute toggle.
	if snap.Muted || slot.lastMuteText != "Mute" {
		t.Fatalf("expected video unmuted initially, got muted=%v label=%q", snap.Muted, slot.lastMuteText)
	}
	if !h.handleVideoClick(ctx, "ob-video-mute-0") {
		t.Fatal("handleVideoClick(ob-video-mute-0) returned false")
	}
	if snap = slot.player.Snapshot(); !snap.Muted || slot.lastMuteText != "Unmute" {
		t.Fatalf("expected video muted after mute click, got muted=%v label=%q", snap.Muted, slot.lastMuteText)
	}
	if !h.handleVideoClick(ctx, "ob-video-mute-0") {
		t.Fatal("second handleVideoClick(ob-video-mute-0) returned false")
	}
	if snap = slot.player.Snapshot(); snap.Muted || slot.lastMuteText != "Mute" {
		t.Fatalf("expected video unmuted after second mute click, got muted=%v label=%q", snap.Muted, slot.lastMuteText)
	}

	// Verify seek buttons are handled.
	if !h.handleVideoClick(ctx, "ob-video-fwd-0") {
		t.Fatal("handleVideoClick(ob-video-fwd-0) returned false")
	}
	if !h.handleVideoClick(ctx, "ob-video-back-0") {
		t.Fatal("handleVideoClick(ob-video-back-0) returned false")
	}

	// Verify tab switch pauses outgoing video and restores frame on return.
	videoTabID := h.Tab.ID
	h.OpenNewTab(ctx)
	if slot.player.Snapshot().Playing {
		t.Fatal("expected video to pause when switching away to a new tab")
	}
	if !h.SwitchToTab(ctx, videoTabID) {
		t.Fatal("SwitchToTab back to video tab failed")
	}
	if page.Probe().Display() == nil {
		t.Fatal("expected non-nil display after switching back to video tab")
	}

	// Verify closing the tab cleans up its video players.
	h.CloseTab(ctx, videoTabID)
	if len(h.Tab.videos) != 0 {
		t.Fatalf("expected new active tab to have 0 videos, got %d", len(h.Tab.videos))
	}
}

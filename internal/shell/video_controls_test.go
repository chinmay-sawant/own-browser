package shell

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/chinmay-sawant/own-browser/internal/media"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/render"
)

func TestVideoControlsHideWhenIdle(t *testing.T) {
	var body bytes.Buffer
	spec := navigation.VideoSpec{ID: "ob-video-0", Controls: true}
	if err := html.Render(&body, buildVideoWidget(spec)); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	page, err := render.NewSize(ctx, "<style>"+browserChromeCSS+"</style>"+body.String(), 900, 700)
	if err != nil {
		t.Fatal(err)
	}
	h := &browserHost{page: page}
	slot := &videoSlot{spec: spec}
	playing := media.Snapshot{Playing: true, FrameSeq: 1}
	sync := func() bool {
		h.syncVideoControls(ctx, slot, playing)
		if err := page.Redraw(ctx); err != nil {
			t.Fatal(err)
		}
		for _, op := range page.Probe().Display().Ops {
			if op.Text == "Mute" {
				return true
			}
		}
		return false
	}

	h.videoActive = time.Now()
	if !sync() {
		t.Fatal("controls missing while active")
	}
	h.videoActive = time.Now().Add(-2 * videoControlsIdle)
	if sync() {
		t.Fatal("controls still shown after idle")
	}
	playing.Playing = false
	if !sync() {
		t.Fatal("controls missing while paused")
	}
}

func TestVideoControlsKeepStateAndQuality(t *testing.T) {
	var body bytes.Buffer
	if err := html.Render(&body, buildVideoWidget(navigation.VideoSpec{ID: "ob-video-0", Controls: true})); err != nil {
		t.Fatal(err)
	}
	loading := (&ytPlayback{duration: 100, start: 10, muted: true}).loadingControls(body.String())
	for _, want := range []string{`>Unmute<`, `>❚❚<`} {
		if !strings.Contains(loading, want) {
			t.Errorf("loading controls lack %s", want)
		}
	}

	root, err := html.Parse(strings.NewReader(body.String() + `<div class="yt-quality"><button id="yt-quality-720">720p</button></div>`))
	if err != nil {
		t.Fatal(err)
	}
	moveQualityIntoPlayer(root)
	var out bytes.Buffer
	if err := html.Render(&out, root); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	bar, quality, back := strings.Index(got, "ob-video-bar"), strings.Index(got, "yt-quality-720"), strings.Index(got, "ob-video-back-0")
	if !(bar < quality && quality < back) {
		t.Errorf("quality is not inside the player bar: %s", got)
	}
}

func TestComposeForgetsVideoControls(t *testing.T) {
	slot := &videoSlot{lastMuteText: "Unmute", controlsHidden: true}
	h := &browserHost{Tab: &Tab{videos: map[string]*videoSlot{"ob-video-0": slot}}}
	h.forgetVideoControls()
	if slot.lastMuteText != "" || slot.controlsHidden {
		t.Fatalf("stale control state survives a new page: %+v", slot)
	}
}

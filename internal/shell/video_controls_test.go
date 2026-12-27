package shell

import (
	"bytes"
	"context"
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

func TestComposeForgetsVideoControls(t *testing.T) {
	slot := &videoSlot{lastMuteText: "Unmute", controlsHidden: true}
	h := &browserHost{Tab: &Tab{videos: map[string]*videoSlot{"ob-video-0": slot}}}
	h.forgetVideoControls()
	if slot.lastMuteText != "" || slot.controlsHidden {
		t.Fatalf("stale control state survives a new page: %+v", slot)
	}
}

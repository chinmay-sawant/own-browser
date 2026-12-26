package shell

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/media"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/ownframe"
	"github.com/hajimehoshi/ebiten/v2"
)

const (
	videoMaxWidth     = 1920
	videoFPS          = 60
	videoTickInterval = 8 * time.Millisecond
	videoControlsIdle = 3 * time.Second
)

type videoSlot struct {
	spec             navigation.VideoSpec
	player           *media.Player
	stream           *mseStreamFeed
	audioStream      *mseStreamFeed
	audioPlaying     func(bool)
	audioSetMuted    func(bool)
	audioClose       func()
	duration, offset float64
	sourceFPS        int
	lastSeq          uint64
	lastTimeText     string
	lastToggleText   string
	lastMuteText     string
	controlsHidden   bool
}

type mseStreamFeed struct {
	mu            sync.Mutex
	closed        bool
	appendedBytes int
	ch            chan []byte
	writer        io.WriteCloser
}

func newMSEStreamFeed(w io.WriteCloser) *mseStreamFeed {
	f := &mseStreamFeed{
		ch:     make(chan []byte, 3),
		writer: w,
	}
	go func() {
		defer w.Close()
		defer f.close()
		for chunk := range f.ch {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}()
	return f
}

// Never block the UI thread behind a paused decoder. SourceBuffer keeps
// updating until a pending chunk has been accepted by the feed.
func (f *mseStreamFeed) append(data []byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || len(data) == 0 {
		return true
	}
	select {
	case f.ch <- data:
		f.appendedBytes += len(data)
		return true
	default:
		return false
	}
}

func (f *mseStreamFeed) close() {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.ch)
	}
	f.mu.Unlock()
}

type tabMediaSink struct {
	host *browserHost
	tab  *Tab
}

func (s *tabMediaSink) resolveSlotID(videoID string) string {
	if s.tab == nil {
		return videoID
	}
	if slot := s.tab.videos[videoID]; slot != nil {
		return slot.spec.ID
	}
	// Map dynamically-created JS <video> MSE streams (e.g. "ob-mse-3") to the
	// sequential "ob-video-N" image slot rendered by splitHTMLBodyAndStyle.
	for i := 0; ; i++ {
		cand := "ob-video-" + strconv.Itoa(i)
		if _, taken := s.tab.videos[cand]; !taken {
			return cand
		}
	}
}

func (s *tabMediaSink) OpenMediaSource(videoID, mimeType string) {
	if s.host == nil || s.tab == nil || videoID == "" {
		return
	}
	if s.tab.videos == nil {
		s.tab.videos = make(map[string]*videoSlot)
	}
	isAudio := strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "audio/")
	slotID := s.resolveSlotID(videoID)
	slot := s.tab.videos[slotID]
	muted := s.tab.playback != nil && s.tab.playback.muted
	if isAudio {
		if slot == nil {
			slot = &videoSlot{
				spec: navigation.VideoSpec{ID: slotID, Controls: true, Autoplay: true},
			}
			s.tab.videos[slotID] = slot
			if videoID != slotID {
				s.tab.videos[videoID] = slot
			}
		}
		if slot.audioStream != nil {
			slot.audioStream.close()
		}
		if slot.audioClose != nil {
			slot.audioClose()
		}
		aw, setMutedFn, setPlaying, closeFn, err := media.NewAudioStreamPlayer(media.Options{
			Muted:        muted,
			DisableAudio: s.host.opts.DisableAudio,
		})
		if err == nil {
			if s.tab.playback != nil && s.tab.playback.paused {
				setPlaying(false)
			}
			slot.audioStream = newMSEStreamFeed(aw)
			slot.audioSetMuted = setMutedFn
			slot.audioPlaying = setPlaying
			slot.audioClose = closeFn
		}
		return
	}

	if slot != nil {
		if slot.stream != nil {
			slot.stream.close()
		}
		if slot.player != nil {
			slot.player.Close()
		}
	}
	if slot == nil {
		slot = &videoSlot{
			spec: navigation.VideoSpec{ID: slotID, Controls: true, Autoplay: true},
		}
	}
	if entry, ok := s.tab.history.Current(); ok && isYouTubeHost(entry.URL) && entry.URL.Path == "/watch" {
		slot.offset = float64(youTubeStart(entry.URL))
		var pr struct {
			VideoDetails  struct{ LengthSeconds string }
			StreamingData struct{ AdaptiveFormats []struct{ Height, FPS int } }
		}
		if blob, ok := extractYouTubeJSON(entry.RawHTML, "ytInitialPlayerResponse"); ok && json.Unmarshal([]byte(blob), &pr) == nil {
			if d, err := strconv.Atoi(pr.VideoDetails.LengthSeconds); err == nil && d > 0 {
				slot.duration = float64(d)
				if s.tab.playback == nil {
					s.tab.playback = &ytPlayback{start: slot.offset, duration: slot.duration}
					for _, f := range pr.StreamingData.AdaptiveFormats {
						if f.Height == 720 {
							s.tab.playback.quality = 720
							break
						}
					}
				}
				slot.offset = s.tab.playback.start
				for _, f := range pr.StreamingData.AdaptiveFormats {
					if f.Height == s.tab.playback.quality {
						slot.sourceFPS = max(slot.sourceFPS, f.FPS)
					}
				}
			}
		}
	}
	fps := videoFPS
	if slot.sourceFPS > 0 {
		fps = min(videoFPS, slot.sourceFPS)
	}
	player, w, err := media.NewStreamPlayer(media.Options{
		RawFrames:    s.tab.playback != nil,
		Muted:        muted,
		MaxWidth:     videoMaxWidth,
		FPS:          fps,
		Autoplay:     true,
		DisableAudio: s.host.opts.DisableAudio,
		OnFrame:      s.host.wake,
	})
	if err != nil {
		return
	}
	if s.tab.playback != nil && s.tab.playback.paused {
		player.Pause()
		if slot.audioPlaying != nil {
			slot.audioPlaying(false)
		}
	}
	slot.player = player
	slot.stream = newMSEStreamFeed(w)
	s.tab.videos[slotID] = slot
	if videoID != slotID {
		s.tab.videos[videoID] = slot
	}
	foundOrder := false
	for _, id := range s.tab.videoOrder {
		if id == slotID {
			foundOrder = true
			break
		}
	}
	if !foundOrder {
		s.tab.videoOrder = append(s.tab.videoOrder, slotID)
	}
	if s.tab == s.host.Tab && s.host.page != nil {
		if !s.host.page.Probe().Ticking() {
			s.host.page.SetTick(s.host.onTick)
		}
		s.host.page.WantFrameIn(videoTickInterval)
		if s.host.wake != nil {
			s.host.wake()
		}
	}
}

func (s *tabMediaSink) AppendMediaBuffer(videoID, mimeType string, data []byte) bool {
	slot := s.lookupSlot(videoID)
	if slot == nil {
		return true
	}
	feed := slot.stream
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "audio/") {
		feed = slot.audioStream
	}
	return feed == nil || feed.append(data)
}

func (s *tabMediaSink) EndMediaStream(videoID string) {
	if s.tab == nil || s.tab.videos == nil {
		return
	}
	slot := s.tab.videos[videoID]
	if slot == nil {
		return
	}
	if slot.stream != nil {
		slot.stream.close()
	}
	if slot.audioStream != nil {
		slot.audioStream.close()
	}
}

func (s *tabMediaSink) lookupSlot(videoID string) *videoSlot {
	if s.tab == nil || len(s.tab.videos) == 0 {
		return nil
	}
	return s.tab.videos[videoID]
}

func (s *tabMediaSink) SetMediaSrc(videoID, srcURL string) {
	if s.host == nil || s.tab == nil || strings.TrimSpace(srcURL) == "" {
		return
	}
	slotID := s.resolveSlotID(videoID)
	if s.tab.videos == nil {
		s.tab.videos = make(map[string]*videoSlot)
	}
	if prev := s.tab.videos[slotID]; prev != nil {
		if prev.stream != nil {
			prev.stream.close()
		}
		if prev.player != nil {
			prev.player.Close()
		}
	}
	player, err := media.NewPlayer(srcURL, media.Options{
		MaxWidth:     videoMaxWidth,
		FPS:          videoFPS,
		DisableAudio: s.host.opts.DisableAudio,
		OnFrame:      s.host.wake,
	})
	if err != nil {
		return
	}
	slot := &videoSlot{
		spec:   navigation.VideoSpec{ID: slotID, SrcURL: srcURL, Controls: true},
		player: player,
	}
	s.tab.videos[slotID] = slot
	if videoID != slotID {
		s.tab.videos[videoID] = slot
	}
	foundOrder := false
	for _, id := range s.tab.videoOrder {
		if id == slotID {
			foundOrder = true
			break
		}
	}
	if !foundOrder {
		s.tab.videoOrder = append(s.tab.videoOrder, slotID)
	}
	if s.tab == s.host.Tab && s.host.page != nil {
		if !s.host.page.Probe().Ticking() {
			s.host.page.SetTick(s.host.onTick)
		}
		s.host.page.WantFrameIn(videoTickInterval)
		if s.host.wake != nil {
			s.host.wake()
		}
	}
}

func (s *tabMediaSink) MediaTime(videoID string) float64 {
	if s.tab != nil {
		if slot := s.tab.videos[videoID]; slot != nil && slot.player != nil {
			return slot.snapshot().CurrentTime
		}
	}
	return -1
}

func (s *tabMediaSink) PlayMedia(videoID string) {
	if slot := s.lookupSlot(videoID); slot != nil && slot.player != nil {
		slot.player.Play()
		slot.syncAudio()
		if s.host != nil && s.tab == s.host.Tab && s.host.page != nil {
			if !s.host.page.Probe().Ticking() {
				s.host.page.SetTick(s.host.onTick)
			}
			s.host.page.WantFrameIn(videoTickInterval)
		}
	}
}

func (slot *videoSlot) syncAudio() {
	if slot.audioPlaying != nil {
		slot.audioPlaying(slot.player.Snapshot().Playing)
	}
}

func (s *tabMediaSink) PauseMedia(videoID string) {
	if slot := s.lookupSlot(videoID); slot != nil && slot.player != nil {
		slot.player.Pause()
		slot.syncAudio()
	}
}

func (s *tabMediaSink) SeekMedia(videoID string, seconds float64) {
	if slot := s.lookupSlot(videoID); slot != nil && slot.player != nil {
		slot.player.Seek(seconds)
	}
}

func (s *tabMediaSink) SetMediaMuted(videoID string, muted bool) {
	if slot := s.lookupSlot(videoID); slot != nil {
		if slot.player != nil {
			slot.player.SetMuted(muted)
		}
		if slot.audioSetMuted != nil {
			slot.audioSetMuted(muted)
		}
	}
}

func videoSlotSuffix(spec navigation.VideoSpec) string {
	if s, ok := strings.CutPrefix(spec.ID, "ob-video-"); ok && s != "" {
		return s
	}
	return strconv.Itoa(spec.Index)
}

func (t *Tab) closeVideos(page *ownframe.Page) {
	if t == nil {
		return
	}
	for id, slot := range t.videos {
		if slot != nil {
			if slot.stream != nil {
				slot.stream.close()
			}
			if slot.audioStream != nil {
				slot.audioStream.close()
			}
			if slot.audioClose != nil {
				slot.audioClose()
			}
			if slot.player != nil {
				slot.player.Close()
			}
		}
		if page != nil {
			page.SetImage(id, nil)
		}
	}
	t.videos = nil
	t.videoOrder = nil
}

func (h *browserHost) startTabVideos(tab *Tab, entry navigation.Entry) {
	if tab == nil {
		return
	}
	h.closeTabVideos(tab)
	if len(entry.Videos) == 0 {
		return
	}
	tab.videos = make(map[string]*videoSlot, len(entry.Videos))
	tab.videoOrder = make([]string, 0, len(entry.Videos))
	for _, spec := range entry.Videos {
		if strings.TrimSpace(spec.SrcURL) == "" {
			continue
		}
		id := spec.ID
		if id == "" {
			id = "ob-video-" + strconv.Itoa(spec.Index)
			spec.ID = id
		}
		player, err := media.NewPlayer(spec.SrcURL, media.Options{
			MaxWidth:     videoMaxWidth,
			FPS:          videoFPS,
			Autoplay:     spec.Autoplay,
			Loop:         spec.Loop,
			Muted:        spec.Muted,
			DisableAudio: h.opts.DisableAudio,
			OnFrame:      h.wake,
		})
		if err != nil {
			continue
		}
		tab.videos[id] = &videoSlot{
			spec:   spec,
			player: player,
		}
		tab.videoOrder = append(tab.videoOrder, id)
	}
	if tab == h.Tab && h.page != nil && len(tab.videos) > 0 {
		if !h.page.Probe().Ticking() {
			h.page.SetTick(h.onTick)
		}
		h.page.WantFrameIn(videoTickInterval)
	}
}

func (h *browserHost) closeTabVideos(tab *Tab) {
	if tab != nil && tab.playback != nil {
		tab.playback.surface.Close()
		tab.playback = nil
	}
	if tab == nil {
		return
	}
	var page *ownframe.Page
	if tab == h.Tab {
		page = h.page
	}
	tab.closeVideos(page)
}

func (h *browserHost) pauseTabVideos(tab *Tab) {
	if tab == nil {
		return
	}
	for _, slot := range tab.videos {
		if slot != nil && slot.player != nil {
			slot.player.Pause()
			slot.syncAudio()
		}
	}
}

func (h *browserHost) restoreTabVideos(ctx context.Context, tab *Tab) {
	if tab == nil || h.page == nil || len(tab.videos) == 0 {
		return
	}
	changed := false
	for _, id := range tab.videoOrder {
		slot := tab.videos[id]
		if slot == nil || slot.player == nil {
			continue
		}
		// Reset cached control text because renderComposed rebuilt the HTML.
		slot.lastToggleText = ""
		slot.lastTimeText = ""
		slot.lastMuteText = ""
		slot.controlsHidden = false
		snap := slot.snapshot()
		if slot.stream != nil && tab.playback != nil {
			h.page.SetImage(slot.spec.ID, tab.playback.surface.Present(slot.player))
			slot.lastSeq = snap.FrameSeq
			changed = true
		} else if len(snap.Frame) > 0 {
			h.page.SetImage(slot.spec.ID, snap.Frame)
			slot.lastSeq = snap.FrameSeq
			changed = true
		}
		if h.syncVideoControls(ctx, slot, snap) {
			changed = true
		}
	}
	if changed {
		_ = h.page.Redraw(ctx)
	}
}

func (slot *videoSlot) snapshot() media.Snapshot {
	snap := slot.player.Snapshot()
	if slot.stream != nil {
		snap.Duration = slot.duration
		snap.CurrentTime += slot.offset
		snap.BufferedUntil += slot.offset
	}
	return snap
}

type videoDrag struct {
	slot                 *videoSlot
	left, width, seconds float64
}

func (h *browserHost) beginVideoDrag(ctx context.Context, box ownframe.Box) (bool, error) {
	suffix, ok := strings.CutPrefix(box.ID, "ob-video-track-")
	if !ok || h.Tab == nil || box.W <= 0 {
		return false, nil
	}
	slot := h.Tab.videos["ob-video-"+suffix]
	if slot == nil || slot.player == nil || slot.snapshot().Duration <= 0 {
		return false, nil
	}
	h.dragVideo = &videoDrag{slot: slot, left: box.X, width: box.W}
	return true, h.moveVideoDrag(ctx, 0, 0)
}

func (h *browserHost) moveVideoDrag(ctx context.Context, _, _ float64) error {
	d := h.dragVideo
	if d == nil {
		return nil
	}
	x, _ := ebiten.CursorPosition()
	snap := d.slot.snapshot()
	d.seconds = max(0, min(1, (float64(x)-d.left)/d.width)) * snap.Duration
	if h.syncVideoControls(ctx, d.slot, snap) {
		return h.page.Redraw(ctx)
	}
	return nil
}

func (h *browserHost) endVideoDrag(ctx context.Context) error {
	d := h.dragVideo
	h.dragVideo = nil
	if d != nil && h.Tab != nil && h.Tab.videos[d.slot.spec.ID] == d.slot {
		h.seekVideo(d.slot, d.seconds)
	}
	return nil
}

func (h *browserHost) seekVideo(slot *videoSlot, seconds float64) {
	if slot.stream == nil {
		slot.player.Seek(seconds)
		return
	}
	entry, ok := h.Tab.history.Current()
	if !ok || !isYouTubeHost(entry.URL) || entry.URL.Path != "/watch" || slot.duration <= 0 {
		return
	}
	quality := 0
	if h.playback != nil {
		quality = h.playback.quality
	}
	h.restartYouTube(slot, seconds, quality)
}

type ytPlayback struct {
	surface         media.Surface
	start, duration float64
	quality         int
	muted, paused   bool
	request         uint64
}

func (h *browserHost) restartYouTube(slot *videoSlot, seconds float64, quality int) {
	if h.live == nil || h.live.runtime.Disposed() || !isYouTubeHost(h.live.base) || h.live.base.Path != "/watch" {
		return
	}
	snap := slot.snapshot()
	seconds = math.Floor(max(0, min(seconds, snap.Duration-1)))
	if h.playback == nil {
		h.playback = &ytPlayback{}
	}
	h.playback.start, h.playback.duration, h.playback.quality = seconds, snap.Duration, quality
	if h.playback.request == 0 {
		h.playback.muted, h.playback.paused = snap.Muted, !snap.Playing
	}
	entry, ok := h.history.Current()
	if !ok || entry.RawHTML == "" {
		return
	}
	slot.player.Pause()
	slot.syncAudio()
	q := entry.URL.Query()
	q.Set("t", strconv.Itoa(int(seconds))+"s")
	entry.URL.RawQuery = q.Encode()
	h.playback.request = h.load(h.Tab, entry.URL, false, true)
	snap.CurrentTime = seconds
	snap.FrameSeq = 0
	snap.Height = 0
	h.syncVideoControls(h.ctx, slot, snap)
}

// While a new stream attaches, keep the controls at the requested timestamp.
func (p *ytPlayback) loadingControls(body string) string {
	if p == nil || p.duration <= 0 {
		return body
	}
	width := strconv.FormatFloat(min(100, 100*p.start/p.duration), 'f', 3, 64)
	body = strings.Replace(body, `id="ob-video-progress-0"`, `id="ob-video-progress-0" style="width:`+width+`%"`, 1)
	// Keep the buttons truthful until the replacement player reports its state.
	if p.muted {
		body = strings.Replace(body, `id="ob-video-mute-0" class="ob-video-btn">Mute<`, `id="ob-video-mute-0" class="ob-video-btn">Unmute<`, 1)
	}
	if !p.paused {
		body = strings.Replace(body, `id="ob-video-toggle-0" class="ob-video-btn">▶<`, `id="ob-video-toggle-0" class="ob-video-btn">❚❚<`, 1)
	}
	return strings.Replace(body, `>0:00 / 0:00</span>`, `>Loading   `+media.FormatTime(p.start)+" / "+media.FormatTime(p.duration)+`</span>`, 1)
}

// forgetVideoControls runs whenever the page is composed: new markup has the
// default controls, so the next tick must write the player's state again, even
// for a paused video.
func (h *browserHost) forgetVideoControls() {
	if h.Tab == nil || len(h.Tab.videos) == 0 {
		return
	}
	for _, slot := range h.Tab.videos {
		slot.lastToggleText, slot.lastTimeText, slot.lastMuteText = "", "", ""
		slot.controlsHidden = false
		slot.lastSeq = 0 // the new markup shows the poster again
	}
	h.wantVideoTick()
}

// wantVideoTick wakes a paused player after input: focusing or typing in a field
// can lay the page out again from its source, which loses the patched controls.
func (h *browserHost) wantVideoTick() {
	if h.page == nil || h.Tab == nil || len(h.Tab.videos) == 0 {
		return
	}
	if !h.page.Probe().Ticking() {
		h.page.SetTick(h.onTick)
	}
	h.page.WantFrameIn(videoTickInterval)
}

// videoControlsReverted reports that the page no longer shows what was last
// written to the player's controls.
func (h *browserHost) videoControlsReverted(slot *videoSlot, suffix string) bool {
	for part, want := range map[string]string{"time": slot.lastTimeText, "mute": slot.lastMuteText} {
		box, ok := h.page.BoxByID("ob-video-" + part + "-" + suffix)
		if ok && want != "" && strings.Join(strings.Fields(box.Text), " ") != strings.Join(strings.Fields(want), " ") {
			return true
		}
	}
	return false
}

// DejaVu, which is bundled, has both glyphs.
func videoToggleIcon(playing bool) string {
	if playing {
		return "❚❚"
	}
	return "▶"
}

func (h *browserHost) syncVideoControls(ctx context.Context, slot *videoSlot, snap media.Snapshot) bool {
	if h.page == nil || slot == nil {
		return false
	}
	suffix := videoSlotSuffix(slot.spec)
	if h.videoControlsReverted(slot, suffix) {
		slot.lastToggleText, slot.lastTimeText, slot.lastMuteText = "", "", ""
		slot.controlsHidden = false
		slot.lastSeq = 0 // and the frame went with them
		h.wantVideoTick()
	}
	toggleText := "Play"
	if snap.Playing {
		toggleText = "Pause"
	}
	preview := h.dragVideo != nil && h.dragVideo.slot == slot
	if preview {
		snap.CurrentTime = h.dragVideo.seconds
	}
	timeText := media.FormatTime(snap.CurrentTime)
	if snap.Duration > 0 {
		timeText += " / " + media.FormatTime(snap.Duration)
	}
	if slot.stream != nil && snap.Height > 0 {
		timeText = strconv.Itoa(snap.Height) + "p    " + timeText
	}
	if snap.FrameSeq == 0 && slot.stream != nil {
		timeText = "Loading   " + timeText
	}
	muteText := "Mute"
	if snap.Muted {
		muteText = "Unmute"
	}
	var edits []ownframe.ElementPatch
	patch := func(part string, edit ownframe.ElementEdit) {
		edits = append(edits, ownframe.ElementPatch{ID: "ob-video-" + part + "-" + suffix, Edits: []ownframe.ElementEdit{edit}})
	}
	if toggleText != slot.lastToggleText {
		t := videoToggleIcon(snap.Playing)
		patch("toggle", ownframe.ElementEdit{Text: &t})
		slot.lastToggleText = toggleText
	}
	if timeText != slot.lastTimeText || preview {
		t := timeText
		if snap.Duration > 0 {
			progress := min(100, 100*snap.CurrentTime/snap.Duration)
			buffered := max(0, min(100-progress, 100*snap.BufferedUntil/snap.Duration-progress))
			if preview || snap.FrameSeq == 0 {
				buffered = 0
			}
			for _, part := range []struct {
				name  string
				width float64
			}{{"progress", progress}, {"buffer", buffered}} {
				style := "width:" + strconv.FormatFloat(part.width, 'f', 3, 64) + "%"
				patch(part.name, ownframe.ElementEdit{Attribute: "style", Value: style})
			}
		}
		patch("time", ownframe.ElementEdit{Text: &t})
		slot.lastTimeText = timeText
	}
	if muteText != slot.lastMuteText {
		t := muteText
		patch("mute", ownframe.ElementEdit{Text: &t})
		slot.lastMuteText = muteText
	}
	// Like other players, the bar leaves a playing video after a quiet spell.
	hide := snap.Playing && snap.FrameSeq > 0 && !preview && time.Since(h.videoActive) > videoControlsIdle
	if hide != slot.controlsHidden {
		style := ""
		if hide {
			style = "visibility:hidden"
		}
		patch("controls", ownframe.ElementEdit{Attribute: "style", Value: style})
		slot.controlsHidden = hide
	}
	if len(edits) == 0 {
		return false
	}
	if err := h.page.PatchElements(ctx, edits); err != nil {
		for _, e := range edits {
			_ = h.page.PatchElement(ctx, e.ID, e.Edits[0])
		}
	}
	return true
}

// videoShortcut handles the usual player keys for the page's first video.
func (h *browserHost) videoShortcut(ctx context.Context, key string) bool {
	if h.Tab == nil || h.page == nil || len(h.Tab.videoOrder) == 0 || h.page.Form().FocusID() != "" {
		return false
	}
	action := map[string]string{
		"m": "mute", "k": "toggle", "space": "toggle",
		"j": "back", "arrowleft": "back", "l": "fwd", "arrowright": "fwd",
	}[key]
	slot := h.Tab.videos[h.Tab.videoOrder[0]]
	if action == "" || slot == nil {
		return false
	}
	return h.handleVideoClick(ctx, "ob-video-"+action+"-"+videoSlotSuffix(slot.spec))
}

func (h *browserHost) handleVideoClick(ctx context.Context, id string) bool {
	if h.Tab == nil || len(h.Tab.videos) == 0 || !strings.HasPrefix(id, "ob-video-") {
		return false
	}
	var action, suffix string
	switch {
	case strings.HasPrefix(id, "ob-video-toggle-"):
		action, suffix = "toggle", strings.TrimPrefix(id, "ob-video-toggle-")
	case strings.HasPrefix(id, "ob-video-img-"):
		action, suffix = "toggle", strings.TrimPrefix(id, "ob-video-img-")
	case strings.HasPrefix(id, "ob-video-back-"):
		action, suffix = "back", strings.TrimPrefix(id, "ob-video-back-")
	case strings.HasPrefix(id, "ob-video-fwd-"):
		action, suffix = "fwd", strings.TrimPrefix(id, "ob-video-fwd-")
	case strings.HasPrefix(id, "ob-video-mute-"):
		action, suffix = "mute", strings.TrimPrefix(id, "ob-video-mute-")
	default:
		return false
	}
	slot := h.Tab.videos["ob-video-"+suffix]
	if slot == nil || slot.player == nil {
		return false
	}
	switch action {
	case "toggle":
		slot.player.Toggle()
		slot.syncAudio()
		if h.playback != nil {
			h.playback.paused = !slot.player.Snapshot().Playing
		}
	case "back":
		h.seekVideo(slot, slot.snapshot().CurrentTime-10)
		if slot.stream != nil {
			return true
		}
	case "fwd":
		h.seekVideo(slot, slot.snapshot().CurrentTime+10)
		if slot.stream != nil {
			return true
		}
	case "mute":
		slot.player.ToggleMute()
		if h.playback != nil {
			h.playback.muted = slot.player.Snapshot().Muted
		}
		if slot.audioSetMuted != nil {
			slot.audioSetMuted(slot.player.Snapshot().Muted)
		}
	}
	h.videoActive = time.Now()
	snap := slot.snapshot()
	changed := h.syncVideoControls(ctx, slot, snap)
	if h.page != nil {
		if changed {
			_ = h.page.Redraw(ctx)
		}
		if snap.Playing || (snap.FrameSeq == 0 && snap.Err == "") {
			if !h.page.Probe().Ticking() {
				h.page.SetTick(h.onTick)
			}
			h.page.WantFrameIn(videoTickInterval)
		}
	}
	return true
}

func (h *browserHost) tickVideos(ctx context.Context) bool {
	if h.Tab == nil || len(h.Tab.videos) == 0 || h.page == nil {
		return false
	}
	// The cursor is reported outside the window too; that movement is not ours.
	x, y := ebiten.CursorPosition()
	width, height := ebiten.WindowSize()
	moved := [2]int{x, y} != h.videoPointer && x >= 0 && x < width && y >= 0 && y < height
	if h.videoPointer = [2]int{x, y}; moved || h.videoActive.IsZero() {
		h.videoActive = time.Now()
	}
	changed := false
	wantMore := false
	for _, id := range h.Tab.videoOrder {
		slot := h.Tab.videos[id]
		if slot == nil || slot.player == nil {
			continue
		}
		snap := slot.snapshot()
		if (h.playback != nil && h.playback.request != 0) || (h.dragVideo != nil && h.dragVideo.slot == slot) {
			wantMore = true
			continue
		}
		if snap.FrameSeq != slot.lastSeq && slot.stream != nil && h.playback != nil {
			h.page.SetImage(slot.spec.ID, h.playback.surface.Present(slot.player))
			slot.lastSeq = snap.FrameSeq
			changed = true
		} else if snap.FrameSeq != slot.lastSeq && len(snap.Frame) > 0 {
			h.page.SetImage(slot.spec.ID, snap.Frame)
			slot.lastSeq = snap.FrameSeq
			changed = true
		}
		if h.syncVideoControls(ctx, slot, snap) {
			changed = true
		}
		if snap.Playing || (snap.FrameSeq == 0 && snap.Err == "") {
			wantMore = true
		}
	}
	if changed {
		_ = h.page.Redraw(ctx)
	}
	if wantMore {
		if !h.page.Probe().Ticking() {
			h.page.SetTick(h.onTick)
		}
		h.page.WantFrameIn(videoTickInterval)
	}
	return changed
}

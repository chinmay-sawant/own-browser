package media

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func generateSampleMP4(t *testing.T) string {
	t.Helper()
	if !Available() {
		t.Skip("ffmpeg not available")
	}
	dst := filepath.Join(t.TempDir(), "sample.mp4")
	cmd := exec.Command("ffmpeg",
		"-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=15:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast",
		"-c:a", "aac", "-shortest",
		dst,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate sample.mp4: %v\n%s", err, out)
	}
	return dst
}

func TestPlayerDecodePlayPauseSeek(t *testing.T) {
	mp4 := generateSampleMP4(t)
	p, err := NewPlayer(mp4, Options{
		FPS:          10,
		MaxWidth:     320,
		DisableAudio: true,
	})
	if err != nil {
		t.Fatalf("NewPlayer: %v", err)
	}
	defer p.Close()

	// Wait for initial preview frame + probed metadata.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s := p.Snapshot()
		if s.FrameSeq > 0 && s.Duration > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	snap := p.Snapshot()
	if snap.FrameSeq == 0 || len(snap.Frame) < 100 {
		t.Fatalf("expected initial preview frame, got seq=%d len=%d", snap.FrameSeq, len(snap.Frame))
	}
	if snap.Width != 320 || snap.Height != 180 {
		t.Fatalf("probed dimensions = %dx%d, want 320x180", snap.Width, snap.Height)
	}
	if snap.Duration < 1.5 || snap.Duration > 2.5 {
		t.Fatalf("probed duration = %.2f, want ~2.0s", snap.Duration)
	}
	firstFrame := append([]byte(nil), snap.Frame...)

	// Play and verify frames advance and change.
	p.Play()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p.Snapshot().FrameSeq >= snap.FrameSeq+4 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	playingSnap := p.Snapshot()
	if playingSnap.FrameSeq < snap.FrameSeq+4 {
		t.Fatalf("expected frames to advance during playback: before=%d after=%d err=%q", snap.FrameSeq, playingSnap.FrameSeq, playingSnap.Err)
	}
	if bytes.Equal(firstFrame, playingSnap.Frame) {
		t.Fatal("expected decoded video frame bytes to change during playback")
	}

	// Pause and seek.
	p.Pause()
	if p.Snapshot().Playing {
		t.Fatal("expected player to be paused")
	}
	p.Seek(1.0)
	if cur := p.Snapshot().CurrentTime; cur < 0.9 || cur > 1.1 {
		t.Fatalf("CurrentTime after Seek(1.0) = %.2f", cur)
	}
}

func TestValidateSourceRejectsFlagsAndBadSchemes(t *testing.T) {
	if _, err := ValidateSource("-i /etc/passwd"); err == nil {
		t.Fatal("expected leading dash to be rejected")
	}
	if _, err := ValidateSource("lavfi://testsrc"); err == nil {
		t.Fatal("expected unsupported scheme to be rejected")
	}
	if got, err := ValidateSource("https://example.com/clip.mp4"); err != nil || got != "https://example.com/clip.mp4" {
		t.Fatalf("valid https URL failed: got=%q err=%v", got, err)
	}
}

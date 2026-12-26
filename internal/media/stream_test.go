package media

import (
	"bytes"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func generateFragmentedMP4(t *testing.T) []byte {
	t.Helper()
	if !Available() {
		t.Skip("ffmpeg not available")
	}
	dst := filepath.Join(t.TempDir(), "frag.mp4")
	cmd := exec.Command("ffmpeg",
		"-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=15:duration=1.5",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		dst,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate frag.mp4: %v\n%s", err, out)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read frag.mp4: %v", err)
	}
	return data
}

func TestStreamPlayerDecodesFragmentedMP4Chunks(t *testing.T) {
	fmp4 := generateFragmentedMP4(t)
	p, w, err := NewStreamPlayer(Options{
		FPS:          15,
		MaxWidth:     320,
		DisableAudio: true,
	})
	if err != nil {
		t.Fatalf("NewStreamPlayer: %v", err)
	}
	defer p.Close()

	// Feed fragmented MP4 in 16 KiB chunks (simulating SourceBuffer.appendBuffer).
	go func() {
		const chunkSize = 16 << 10
		for off := 0; off < len(fmp4); off += chunkSize {
			end := min(len(fmp4), off+chunkSize)
			if _, err := w.Write(fmp4[off:end]); err != nil {
				return
			}
		}
		_ = w.Close()
	}()

	var firstFrame []byte
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s := p.Snapshot()
		if s.FrameSeq > 0 && len(firstFrame) == 0 {
			firstFrame = append([]byte(nil), s.Frame...)
		}
		if s.FrameSeq >= 5 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	snap := p.Snapshot()
	if snap.FrameSeq < 5 {
		t.Fatalf("expected >=5 decoded MSE frames, got seq=%d err=%q", snap.FrameSeq, snap.Err)
	}
	if len(firstFrame) < 100 || len(snap.Frame) < 100 {
		t.Fatalf("expected valid JPEG frames, got first=%d latest=%d", len(firstFrame), len(snap.Frame))
	}
	if bytes.Equal(firstFrame, snap.Frame) {
		t.Fatal("expected MSE stream frames to advance over time")
	}
}

func TestVideoSurfacePauseAndResume(t *testing.T) {
	data := generateFragmentedMP4(t)
	p, w, err := NewStreamPlayer(Options{FPS: 60, RawFrames: true, DisableAudio: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.Pause()
	go func() { defer w.Close(); _, _ = w.Write(data) }()
	var surface Surface
	defer surface.Close()
	wait := func(seq uint64) {
		deadline := time.Now().Add(4 * time.Second)
		for p.Snapshot().FrameSeq < seq && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if snap := p.Snapshot(); snap.FrameSeq < seq {
			t.Fatalf("stuck at %d: %s", snap.FrameSeq, snap.Err)
		}
	}
	wait(1)
	key := bytes.Clone(surface.Present(p))
	img, _, err := image.Decode(bytes.NewReader(key))
	if err != nil || img.Bounds().Dx() != 320 {
		t.Fatalf("first frame: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if p.Snapshot().FrameSeq != 1 {
		t.Fatal("advanced while paused")
	}
	p.Play()
	wait(5)
	next := bytes.Clone(surface.Present(p))
	if _, _, err := image.Decode(bytes.NewReader(key)); err != nil {
		t.Fatal("previous frame retired while the window may still draw it")
	}
	for _, seq := range []uint64{10, 15} {
		wait(seq)
		next = bytes.Clone(surface.Present(p))
	}
	if _, _, err := image.Decode(bytes.NewReader(key)); err == nil {
		t.Fatal("old handle was not retired")
	}
	if _, _, err := image.Decode(bytes.NewReader(next)); err != nil {
		t.Fatal(err)
	}
}

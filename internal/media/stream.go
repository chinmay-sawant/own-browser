package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NewStreamPlayer creates a Player that decodes progressive or fragmented
// media bytes (such as MediaSource Extensions SourceBuffer.appendBuffer chunks)
// written to the returned WriteCloser. Closing the writer signals end-of-stream.
func NewStreamPlayer(opts Options) (*Player, io.WriteCloser, error) {
	ffmpegBin, err := findMediaTool("ffmpeg")
	if err != nil {
		return nil, nil, errors.New("ffmpeg not found in PATH")
	}
	if opts.FPS <= 0 {
		opts.FPS = defaultFPS
	}
	if opts.MaxWidth <= 0 {
		opts.MaxWidth = defaultMaxWidth
	}

	pr, pw := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	p := &Player{
		src:          "pipe:0",
		freeFrames:   make(chan *image.RGBA, 3),
		opts:         opts,
		ffmpegBin:    ffmpegBin,
		playing:      true,
		muted:        opts.Muted,
		streamCancel: cancel,
		streamDone:   done,
	}

	go func() {
		defer close(done)
		defer cancel()
		defer pr.Close()
		stop := context.AfterFunc(ctx, func() { _ = pr.Close() })
		defer stop()

		vf := fmt.Sprintf("scale='min(%d,iw)':-2,fps=%d", p.opts.MaxWidth, p.opts.FPS)
		codec := []string{"-vcodec", "mjpeg", "-q:v", "3", "pipe:1"}
		if opts.RawFrames {
			codec = []string{"-vcodec", "pam", "-pix_fmt", "rgba", "pipe:1"}
		}
		args := []string{
			"-nostdin",
			"-loglevel", "error",
			"-probesize", "32768", "-analyzeduration", "500000",
			"-i", "pipe:0",
			"-an",
			"-vf", vf,
			"-f", "image2pipe",
		}
		cmd := mediaCommand(ctx, p.ffmpegBin, append(args, codec...)...)
		cmd.Stdin = pr
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			p.setError(err.Error())
			return
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			p.setError(err.Error())
			return
		}

		frameDur := time.Second / time.Duration(p.opts.FPS)
		var nextFrame time.Time
		frameIdx := 0

		// Bound decoded lookahead and report only frames ready for display.
		type decodedFrame struct {
			encoded []byte
			pixels  *image.RGBA
		}
		capacity := min(120, 3*p.opts.FPS)
		if opts.RawFrames {
			capacity = 3
		}
		frames := make(chan decodedFrame, capacity)
		emit := func(f decodedFrame) bool {
			select {
			case frames <- f:
				return true
			case <-ctx.Done():
				return false
			}
		}
		go func() {
			defer close(frames)
			if opts.RawFrames {
				p.readSurfaces(stdout, func(img *image.RGBA) bool { return emit(decodedFrame{pixels: img}) })
			} else {
				readJPEGFrames(stdout, func(data []byte) bool { return emit(decodedFrame{encoded: data}) })
			}
		}()
		for frame := range frames {
			if delay := time.Until(nextFrame); delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
				case <-timer.C:
				}
			}
			p.mu.Lock()
			for frameIdx > 0 && p.resume != nil && !p.closed {
				resumed := p.resume
				p.mu.Unlock()
				select {
				case <-ctx.Done():
				case <-resumed:
				}
				p.mu.Lock()
				nextFrame = time.Time{}
			}
			if p.closed || ctx.Err() != nil {
				p.mu.Unlock()
				break
			}
			if time.Since(nextFrame) > frameDur {
				nextFrame = time.Now()
			}
			nextFrame = nextFrame.Add(frameDur)
			if frame.pixels != nil {
				p.width, p.height = frame.pixels.Rect.Dx(), frame.pixels.Rect.Dy()
			} else if frameIdx == 0 {
				if info, err := jpeg.DecodeConfig(bytes.NewReader(frame.encoded)); err == nil {
					p.width, p.height = info.Width, info.Height
				}
			}
			p.recycle(p.pixels)
			p.frame, p.pixels = frame.encoded, frame.pixels
			p.frameSeq++
			p.currentTime = float64(frameIdx) / float64(p.opts.FPS)
			frameIdx++
			p.bufferedUntil = float64(frameIdx+len(frames)) / float64(p.opts.FPS)
			p.readyState = 4
			p.mu.Unlock()
			p.notify()
		}
		_ = cmd.Wait()
		if ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		if !p.closed {
			if frameIdx == 0 && stderr.Len() > 0 {
				p.errMsg = strings.TrimSpace(stderr.String())
			}
			p.playing = false
			p.ended = true
		}
		p.mu.Unlock()
		p.notify()
	}()

	return p, pw, nil
}

// NewAudioStreamPlayer decodes progressive or fragmented audio bytes (such as
// MSE audio/* SourceBuffer.appendBuffer chunks) written to the returned
// WriteCloser and plays them via Ebiten audio.
func NewAudioStreamPlayer(opts Options) (io.WriteCloser, func(muted bool), func(playing bool), func(), error) {
	if opts.DisableAudio {
		return nopWriteCloser{}, func(bool) {}, func(bool) {}, func() {}, nil
	}
	ffmpegBin, err := findMediaTool("ffmpeg")
	if err != nil {
		return nil, nil, nil, nil, errors.New("ffmpeg not found in PATH")
	}
	actx := getAudioContext()
	if actx == nil {
		return nopWriteCloser{}, func(bool) {}, func(bool) {}, func() {}, nil
	}
	sr := actx.SampleRate()
	if sr <= 0 {
		sr = audioSampleRate
	}
	pr, pw := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())

	cmd := mediaCommand(ctx, ffmpegBin,
		"-nostdin",
		"-loglevel", "error",
		"-probesize", "32768",
		"-analyzeduration", "500000",
		"-i", "pipe:0",
		"-vn",
		"-f", "s16le",
		"-ac", "2",
		"-ar", strconv.Itoa(sr),
		"-flush_packets", "1",
		"pipe:1",
	)
	cmd.Stdin = pr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = pr.Close()
		_ = pw.Close()
		return nil, nil, nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = pr.Close()
		_ = pw.Close()
		return nil, nil, nil, nil, err
	}
	ap, err := actx.NewPlayer(eofOnCloseReader{r: stdout})
	if err != nil {
		cancel()
		_ = pr.Close()
		_ = pw.Close()
		_ = cmd.Wait()
		return nil, nil, nil, nil, err
	}
	if opts.Muted {
		ap.SetVolume(0)
	}
	ap.Play()
	go func() {
		_ = cmd.Wait()
		_ = pr.Close()
	}()
	var closeOnce sync.Once
	var closedMu sync.Mutex
	isClosed := false
	setMutedFn := func(muted bool) {
		closedMu.Lock()
		defer closedMu.Unlock()
		if isClosed {
			return
		}
		if muted {
			ap.SetVolume(0)
		} else {
			ap.SetVolume(1)
		}
	}
	setPlaying := func(playing bool) {
		closedMu.Lock()
		defer closedMu.Unlock()
		if isClosed {
			return
		}
		if playing {
			ap.Play()
		} else {
			ap.Pause()
		}
	}
	closeFn := func() {
		closeOnce.Do(func() {
			closedMu.Lock()
			isClosed = true
			closedMu.Unlock()
			ap.Pause()
			_ = ap.Close()
			cancel()
			_ = pw.Close()
			_ = pr.Close()
		})
	}
	return pw, setMutedFn, setPlaying, closeFn, nil
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopWriteCloser) Close() error                { return nil }

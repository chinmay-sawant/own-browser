package media

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hajimehoshi/ebiten/v2/audio"
)

const (
	defaultFPS       = 15
	defaultMaxWidth  = 854
	audioSampleRate  = 44100
	maxDownloadBytes = 64 << 20
)

// Options configures a media Player instance.
type Options struct {
	RawFrames    bool
	MaxWidth     int
	FPS          int
	Autoplay     bool
	Loop         bool
	Muted        bool
	DisableAudio bool
	OnFrame      func() // optional wakeup callback when a new frame arrives
}

// Snapshot is an immutable point-in-time view of player state for the UI.
type Snapshot struct {
	Playing       bool
	Ended         bool
	Muted         bool
	BufferedUntil float64
	CurrentTime   float64
	Duration      float64
	Width         int
	Height        int
	ReadyState    int // 0=HAVE_NOTHING, 1=HAVE_METADATA, 2=HAVE_CURRENT_DATA, 4=HAVE_ENOUGH_DATA
	Frame         []byte
	FrameSeq      uint64
	Err           string
}

// Player decodes progressive video/audio streams using ffmpeg and exposes
// JPEG frames for ownframe.Page.SetImage alongside optional Ebiten audio.
type Player struct {
	freeFrames chan *image.RGBA
	pixels     *image.RGBA
	src        string
	localPath  string
	tempFile   string
	opts       Options
	ffmpegBin  string
	ffprobeBin string

	mu            sync.Mutex
	playing       bool
	ended         bool
	muted         bool
	bufferedUntil float64
	currentTime   float64
	duration      float64
	width         int
	height        int
	hasAudio      bool
	readyState    int
	frame         []byte
	frameSeq      uint64
	errMsg        string
	closed        bool

	streamCancel context.CancelFunc
	streamDone   chan struct{}
	resume       chan struct{}
	audioPlayer  *audio.Player
	audioCancel  context.CancelFunc
}

var (
	audioCtxOnce sync.Once
	sharedAudio  *audio.Context
)

func getAudioContext() *audio.Context {
	if c := audio.CurrentContext(); c != nil {
		return c
	}
	audioCtxOnce.Do(func() {
		defer func() { _ = recover() }()
		sharedAudio = audio.NewContext(audioSampleRate)
	})
	return sharedAudio
}

// Available reports whether ffmpeg is available on PATH.
func Available() bool {
	_, err := findMediaTool("ffmpeg")
	return err == nil
}

// ValidateSource validates that src is a safe HTTP(S) URL or local file path
// without leading dashes that could be interpreted as ffmpeg flags.
func ValidateSource(src string) (string, error) {
	s := strings.TrimSpace(src)
	if s == "" {
		return "", errors.New("empty media source")
	}
	if strings.HasPrefix(s, "-") {
		return "", errors.New("invalid media source")
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return "", errors.New("invalid media URL")
		}
		return u.String(), nil
	}
	if strings.HasPrefix(s, "file://") {
		u, err := url.Parse(s)
		if err != nil || u.Path == "" {
			return "", errors.New("invalid file URL")
		}
		return u.Path, nil
	}
	if strings.Contains(s, "://") {
		return "", fmt.Errorf("unsupported media scheme in %q", s)
	}
	return s, nil
}

// NewPlayer creates a Player for src, probes metadata asynchronously, and
// decodes an initial poster frame (or starts playback if opts.Autoplay is set).
func NewPlayer(src string, opts Options) (*Player, error) {
	cleanSrc, err := ValidateSource(src)
	if err != nil {
		return nil, err
	}
	ffmpegBin, err := findMediaTool("ffmpeg")
	if err != nil {
		return nil, errors.New("ffmpeg not found in PATH")
	}
	ffprobeBin, _ := findMediaTool("ffprobe")
	if opts.FPS <= 0 {
		opts.FPS = defaultFPS
	}
	if opts.MaxWidth <= 0 {
		opts.MaxWidth = defaultMaxWidth
	}
	p := &Player{
		src:        cleanSrc,
		opts:       opts,
		ffmpegBin:  ffmpegBin,
		ffprobeBin: ffprobeBin,
		muted:      opts.Muted,
		hasAudio:   true,
	}
	go p.init()
	return p, nil
}

func (p *Player) init() {
	if !p.prepareLocalSource() {
		return
	}
	p.probe()
	p.mu.Lock()
	closed := p.closed
	autoplay := p.opts.Autoplay
	p.mu.Unlock()
	if closed {
		return
	}
	if autoplay {
		p.Play()
		return
	}
	// Decode a single preview frame at t=0 so the player shows the video immediately.
	p.decodeSingleFrame(0)
}

func (p *Player) prepareLocalSource() bool {
	if !strings.HasPrefix(p.src, "http://") && !strings.HasPrefix(p.src, "https://") {
		p.mu.Lock()
		p.localPath = p.src
		p.mu.Unlock()
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.src, nil)
	if err != nil {
		p.setError(err.Error())
		return false
	}
	req.Header.Set("User-Agent", "OwnBrowser/0.1 (+https://github.com/chinmay-sawant/own-browser)")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		p.setError(err.Error())
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		p.setError(fmt.Sprintf("HTTP %d", resp.StatusCode))
		return false
	}
	f, err := os.CreateTemp("", "own-browser-media-*")
	if err != nil {
		p.setError(err.Error())
		return false
	}
	path := f.Name()
	_, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxDownloadBytes))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(path)
		if copyErr != nil {
			p.setError(copyErr.Error())
		} else {
			p.setError(closeErr.Error())
		}
		return false
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = os.Remove(path)
		return false
	}
	p.localPath = path
	p.tempFile = path
	p.mu.Unlock()
	return true
}

func (p *Player) inputPath() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.localPath != "" {
		return p.localPath
	}
	return p.src
}

func (p *Player) probe() {
	if p.ffprobeBin == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := mediaCommand(ctx, p.ffprobeBin,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		p.inputPath(),
	)
	out, err := cmd.Output()
	if err != nil {
		return
	}
	var info struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			Duration  string `json:"duration"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return
	}
	var dur float64
	if d, err := strconv.ParseFloat(info.Format.Duration, 64); err == nil && !math.IsNaN(d) && d > 0 {
		dur = d
	}
	var w, h int
	hasAudio := false
	for _, st := range info.Streams {
		switch st.CodecType {
		case "video":
			if w == 0 && st.Width > 0 {
				w, h = st.Width, st.Height
			}
			if dur == 0 {
				if d, err := strconv.ParseFloat(st.Duration, 64); err == nil && d > 0 {
					dur = d
				}
			}
		case "audio":
			hasAudio = true
		}
	}
	p.mu.Lock()
	p.duration = dur
	p.width = w
	p.height = h
	p.hasAudio = hasAudio
	if p.readyState < 1 {
		p.readyState = 1
	}
	p.mu.Unlock()
	p.notify()
}

func (p *Player) decodeSingleFrame(atSec float64) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := []string{"-nostdin", "-loglevel", "error"}
	if atSec > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.3f", atSec))
	}
	vf := fmt.Sprintf("scale='min(%d,iw)':-2", p.opts.MaxWidth)
	args = append(args, "-i", p.inputPath(), "-frames:v", "1", "-vf", vf, "-f", "image2pipe", "-vcodec", "mjpeg", "-q:v", "5", "pipe:1")
	cmd := mediaCommand(ctx, p.ffmpegBin, args...)
	out, err := cmd.Output()
	if err != nil || len(out) < 4 {
		return
	}
	p.mu.Lock()
	if !p.closed && !p.playing {
		p.frame = out
		p.frameSeq++
		if p.readyState < 2 {
			p.readyState = 2
		}
	}
	p.mu.Unlock()
	p.notify()
}

// Snapshot returns the current state and latest JPEG frame.
func (p *Player) Snapshot() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Snapshot{
		Playing:       p.playing,
		Ended:         p.ended,
		Muted:         p.muted,
		CurrentTime:   p.currentTime,
		BufferedUntil: p.bufferedUntil,
		Duration:      p.duration,
		Width:         p.width,
		Height:        p.height,
		ReadyState:    p.readyState,
		Frame:         p.frame,
		FrameSeq:      p.frameSeq,
		Err:           p.errMsg,
	}
}

// Play starts or resumes playback from the current position.
func (p *Player) Play() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	if p.src == "pipe:0" {
		if p.resume != nil {
			close(p.resume)
			p.resume = nil
			p.playing = true
		}
		p.mu.Unlock()
		return
	}
	if p.ended {
		p.currentTime = 0
		p.ended = false
	}
	if p.playing {
		p.mu.Unlock()
		return
	}
	startAt := p.currentTime
	p.playing = true
	p.errMsg = ""
	p.mu.Unlock()

	p.startStream(startAt)
	p.notify()
}

// Pause halts playback at the current timestamp.
func (p *Player) Pause() {
	p.mu.Lock()
	if !p.playing {
		p.mu.Unlock()
		return
	}
	p.playing = false
	if p.src == "pipe:0" {
		p.resume = make(chan struct{})
		p.mu.Unlock()
		return
	}
	cancel := p.streamCancel
	p.streamCancel = nil
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	p.stopAudio()
	p.notify()
}

// Toggle switches between playing and paused states.
func (p *Player) Toggle() {
	p.mu.Lock()
	playing := p.playing
	p.mu.Unlock()
	if playing {
		p.Pause()
	} else {
		p.Play()
	}
}

// Seek moves playback to the given timestamp in seconds.
func (p *Player) Seek(seconds float64) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	if p.src == "pipe:0" {
		// A forward-only decoder cannot seek. The source must supply new segments.
		p.mu.Unlock()
		return
	}
	if seconds < 0 {
		seconds = 0
	}
	if p.duration > 0 && seconds > p.duration {
		seconds = p.duration
	}
	p.currentTime = seconds
	p.ended = false
	wasPlaying := p.playing
	cancel := p.streamCancel
	p.streamCancel = nil
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	p.stopAudio()

	if wasPlaying {
		p.startStream(seconds)
	} else {
		go p.decodeSingleFrame(seconds)
	}
	p.notify()
}

// SeekBy shifts playback relative to the current timestamp.
func (p *Player) SeekBy(delta float64) {
	p.mu.Lock()
	cur := p.currentTime
	p.mu.Unlock()
	p.Seek(cur + delta)
}

// SetMuted sets audio mute state.
func (p *Player) SetMuted(muted bool) {
	p.mu.Lock()
	p.muted = muted
	ap := p.audioPlayer
	p.mu.Unlock()
	if ap != nil {
		if muted {
			ap.SetVolume(0)
		} else {
			ap.SetVolume(1)
		}
	}
	p.notify()
}

// ToggleMute toggles audio mute state.
func (p *Player) ToggleMute() {
	p.mu.Lock()
	m := !p.muted
	p.mu.Unlock()
	p.SetMuted(m)
}

// Close stops all subprocesses and releases resources.
func (p *Player) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.playing = false
	cancel := p.streamCancel
	p.streamCancel = nil
	tmp := p.tempFile
	p.tempFile = ""
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	p.stopAudio()
	if tmp != "" {
		_ = os.Remove(tmp)
	}
}

func (p *Player) notify() {
	if p.opts.OnFrame != nil {
		p.opts.OnFrame()
	}
}

func (p *Player) startStream(startAt float64) {
	p.mu.Lock()
	if p.streamCancel != nil {
		p.streamCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	p.streamCancel = cancel
	p.streamDone = done
	hasAudio := p.hasAudio
	p.mu.Unlock()

	if !p.opts.DisableAudio && hasAudio {
		go p.startAudio(ctx, startAt)
	}

	go func() {
		defer close(done)
		defer cancel()

		args := []string{"-nostdin", "-loglevel", "error"}
		if startAt > 0 {
			args = append(args, "-ss", fmt.Sprintf("%.3f", startAt))
		}
		vf := fmt.Sprintf("scale='min(%d,iw)':-2,fps=%d", p.opts.MaxWidth, p.opts.FPS)
		args = append(args,
			"-i", p.inputPath(),
			"-an",
			"-vf", vf,
			"-f", "image2pipe",
			"-vcodec", "mjpeg",
			"-q:v", "6",
			"pipe:1",
		)
		cmd := mediaCommand(ctx, p.ffmpegBin, args...)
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
		wallStart := time.Now()
		frameIdx := 0

		readJPEGFrames(stdout, func(jpeg []byte) bool {
			if ctx.Err() != nil {
				return false
			}
			// Pace frame emission to real-time playback speed.
			target := wallStart.Add(time.Duration(frameIdx) * frameDur)
			if sleep := time.Until(target); sleep > 0 {
				timer := time.NewTimer(sleep)
				select {
				case <-ctx.Done():
					timer.Stop()
					return false
				case <-timer.C:
				}
			}
			elapsed := float64(frameIdx) / float64(p.opts.FPS)
			frameIdx++

			p.mu.Lock()
			if p.closed || !p.playing {
				p.mu.Unlock()
				return false
			}
			p.frame = jpeg
			p.frameSeq++
			p.currentTime = startAt + elapsed
			p.readyState = 4
			p.mu.Unlock()
			p.notify()
			return true
		})

		_ = cmd.Wait()
		if ctx.Err() != nil {
			return
		}

		p.mu.Lock()
		if p.closed || !p.playing {
			p.mu.Unlock()
			return
		}
		if frameIdx == 0 && stderr.Len() > 0 {
			p.errMsg = strings.TrimSpace(stderr.String())
			p.playing = false
			p.mu.Unlock()
			p.notify()
			return
		}
		loop := p.opts.Loop
		if !loop {
			p.playing = false
			p.ended = true
			if p.duration > 0 {
				p.currentTime = p.duration
			}
		} else {
			p.currentTime = 0
		}
		p.mu.Unlock()
		p.stopAudio()
		p.notify()

		if loop {
			p.startStream(0)
		}
	}()
}

func (p *Player) startAudio(parent context.Context, startAt float64) {
	actx := getAudioContext()
	if actx == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	args := []string{"-nostdin", "-loglevel", "error"}
	if startAt > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.3f", startAt))
	}
	args = append(args, "-i", p.inputPath(), "-vn", "-f", "s16le", "-ac", "2", "-ar", strconv.Itoa(audioSampleRate), "pipe:1")
	cmd := mediaCommand(ctx, p.ffmpegBin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return
	}
	// Wrap stdout in eofOnCloseReader so ebiten/v2/audio neither sees *os.File's
	// Seek() method ("illegal seek") nor fails when ffmpeg exits/cancels and
	// closes the pipe ("file already closed" -> clean io.EOF).
	ap, err := actx.NewPlayer(eofOnCloseReader{r: stdout})
	if err != nil {
		cancel()
		_ = cmd.Wait()
		return
	}

	p.mu.Lock()
	if p.closed || !p.playing || parent.Err() != nil {
		p.mu.Unlock()
		_ = ap.Close()
		cancel()
		_ = cmd.Wait()
		return
	}
	if p.muted {
		ap.SetVolume(0)
	}
	p.audioPlayer = ap
	p.audioCancel = cancel
	p.mu.Unlock()

	ap.Play()
	_ = cmd.Wait()
}

type eofOnCloseReader struct {
	r io.Reader
}

func (e eofOnCloseReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && (errors.Is(err, os.ErrClosed) || strings.Contains(err.Error(), "file already closed")) {
		return n, io.EOF
	}
	return n, err
}

func (p *Player) stopAudio() {
	p.mu.Lock()
	ap := p.audioPlayer
	ac := p.audioCancel
	p.audioPlayer = nil
	p.audioCancel = nil
	p.mu.Unlock()
	if ap != nil {
		ap.Pause()
		_ = ap.Close()
	}
	if ac != nil {
		ac()
	}
}

func (p *Player) setError(msg string) {
	p.mu.Lock()
	p.errMsg = msg
	p.playing = false
	p.mu.Unlock()
	p.notify()
}

// readJPEGFrames scans an MJPEG byte stream for SOI (0xFF 0xD8) .. EOI (0xFF 0xD9)
// frames and invokes emit with a fresh copy of each complete JPEG frame.
func readJPEGFrames(r io.Reader, emit func([]byte) bool) {
	br := bufio.NewReaderSize(r, 64<<10)
	var buf []byte
	inFrame := false
	var prev byte
	hasPrev := false

	for {
		b, err := br.ReadByte()
		if err != nil {
			return
		}
		if !inFrame {
			if hasPrev && prev == 0xFF && b == 0xD8 {
				inFrame = true
				buf = append(buf[:0], 0xFF, 0xD8)
				hasPrev = false
				continue
			}
			prev = b
			hasPrev = true
			continue
		}
		buf = append(buf, b)
		if len(buf) >= 2 && buf[len(buf)-2] == 0xFF && buf[len(buf)-1] == 0xD9 {
			frame := append([]byte(nil), buf...)
			inFrame = false
			hasPrev = false
			if !emit(frame) {
				return
			}
		}
	}
}

// FormatTime formats seconds as M:SS or H:MM:SS.
func FormatTime(seconds float64) string {
	if math.IsNaN(seconds) || seconds < 0 {
		seconds = 0
	}
	total := int(seconds)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

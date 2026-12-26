package shell

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/media"
)

func TestShellMSEEndToEnd(t *testing.T) {
	if !media.Available() {
		t.Skip("ffmpeg not available")
	}
	dst := filepath.Join(t.TempDir(), "frag.mp4")
	cmd := exec.Command("ffmpeg",
		"-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=15:duration=1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		dst,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg generate frag.mp4: %v\n%s", err, out)
	}
	fmp4, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read frag.mp4: %v", err)
	}

	pageHTML := `<!doctype html><html><body>
		<video id="v" controls autoplay width="320" height="180"></video>
		<script>
			const v = document.getElementById("v");
			const ms = new MediaSource();
			v.src = URL.createObjectURL(ms);
			ms.addEventListener("sourceopen", async () => {
				try {
					const sb = ms.addSourceBuffer('video/mp4; codecs="avc1.42E01E"');
					const resp = await fetch("/clip.mp4");
					console.log("fetch:", resp.status, typeof resp.body);
					const reader = resp.body.getReader();
					const chunks = [];
					while (true) {
						const {value, done} = await reader.read();
						if (done) break;
						chunks.push(value);
					}
					console.log("chunks:", chunks.length, chunks[0] && chunks[0].byteLength);
					sb.addEventListener("updateend", () => {
						if (ms.readyState === "open") ms.endOfStream();
					});
					if (chunks.length > 0) sb.appendBuffer(chunks[0]);
				} catch (e) {
					console.log("mse-err:", String(e));
				}
			});

			const xhr = new XMLHttpRequest();
			xhr.open("GET", "/clip.mp4");
			xhr.responseType = "arraybuffer";
			xhr.onload = () => {
				const u = new Uint8Array(xhr.response);
				const tag = String.fromCharCode(u[4], u[5], u[6], u[7]);
				console.log("xhr-ab:", u.byteLength, tag);
			};
			xhr.send();
		</script>
	</body></html>`

	tr := remoteSiteTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/clip.mp4" {
			h := make(http.Header)
			h.Set("Content-Type", "video/mp4")
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     http.StatusText(http.StatusOK),
				Header:     h,
				Body:       io.NopCloser(bytes.NewReader(fmp4)),
				Request:    req,
			}, nil
		}
		return makeHTTPResp(req, http.StatusOK, "text/html; charset=utf-8", pageHTML), nil
	})
	h := newRemoteTestHost(t, RunOptions{
		SandboxFactory: remoteScriptSandboxFactory(t),
		DisableAudio:   true,
	}, tr)

	navigateAndWait(t, h, "http://app.test/")

	ctx := t.Context()
	var frame []byte
	var xhrOK bool
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		_ = h.onTick(ctx)
		if h.Tab != nil && len(h.Tab.videos) > 0 {
			for _, slot := range h.Tab.videos {
				if slot != nil && slot.player != nil {
					if s := slot.player.Snapshot(); s.FrameSeq >= 3 && len(s.Frame) > 100 {
						frame = s.Frame
						break
					}
				}
			}
		}
		if h.live != nil {
			for _, entry := range h.live.runtime.Console().Entries() {
				if strings.Contains(entry, "xhr-ab:") && strings.Contains(entry, "ftyp") {
					xhrOK = true
				}
			}
		}
		if len(frame) > 0 && xhrOK {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if len(frame) < 100 || frame[0] != 0xFF || frame[1] != 0xD8 {
		var logs []string
		if h.live != nil {
			logs = h.live.runtime.Console().Entries()
		}
		t.Fatalf("expected decoded JPEG frame from fetch->ReadableStream->MSE pipeline, got len=%d (console=%v msg=%q)", len(frame), logs, h.message)
	}
	if got, err := h.live.runtime.Eval(ctx, "media-clock", "String(document.getElementById('v').currentTime > 0)"); err != nil || got != "true" {
		t.Fatalf("JS clock did not advance with decoded frames: %s %v", got, err)
	}
	if !xhrOK {
		var logs []string
		if h.live != nil {
			logs = h.live.runtime.Console().Entries()
		}
		t.Fatalf("expected XHR responseType=arraybuffer to decode ftyp header; console=%v", logs)
	}
}

func TestHelperElementCannotMutePlayingVideo(t *testing.T) {
	muted := false
	slot := &videoSlot{audioSetMuted: func(m bool) { muted = m }}
	s := tabMediaSink{tab: &Tab{videos: map[string]*videoSlot{"ob-mse-3": slot, "ob-video-0": slot}, videoOrder: []string{"ob-video-0"}}}
	s.SetMediaMuted("ob-mse-1", true)
	if muted {
		t.Fatal("unrelated element muted active stream")
	}
	s.SetMediaMuted("ob-mse-3", true)
	if !muted {
		t.Fatal("active element mute was lost")
	}
}

func TestPausedDecoderDoesNotBlockUI(t *testing.T) {
	f := &mseStreamFeed{ch: make(chan []byte, 1)}
	if !f.append([]byte("a")) {
		t.Fatal("first append failed")
	}
	done := make(chan bool, 1)
	go func() { done <- f.append([]byte("b")) }()
	select {
	case accepted := <-done:
		if accepted {
			t.Fatal("full queue accepted data")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked the UI thread")
	}
	if string(<-f.ch) != "a" || !f.append([]byte("b")) || string(<-f.ch) != "b" || f.appendedBytes != 2 {
		t.Fatal("out-of-order retry")
	}
}

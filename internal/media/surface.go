package media

import (
	"bufio"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"sync"
)

// OwnFrame takes encoded images. Keep live pixels in process and give its
// image decoder a short, opaque handle instead of recompressing every frame.
const frameMagic = "OBFrame1"

type frameKey [len(frameMagic) + 16]byte

var surfaces sync.Map

func init() {
	image.RegisterFormat("own-browser-frame", frameMagic, resolveFrame, func(r io.Reader) (image.Config, error) {
		img, err := resolveFrame(r)
		if err != nil {
			return image.Config{}, err
		}
		return image.Config{ColorModel: color.RGBAModel, Width: img.Bounds().Dx(), Height: img.Bounds().Dy()}, nil
	})
}

func resolveFrame(r io.Reader) (image.Image, error) {
	var key frameKey
	if _, err := io.ReadFull(r, key[:]); err != nil {
		return nil, err
	}
	if img, ok := surfaces.Load(key); ok {
		return img.(*image.RGBA), nil
	}
	return nil, errors.New("expired video frame")
}

// Surface belongs to the window thread. The window may still draw an older
// frame after a newer one is presented, so pixels stay valid for two more
// presentations, including while a seek is waiting for a replacement decoder.
type Surface struct {
	key frameKey
	old [2]frameKey
}

// Present transfers ownership of the newest decoded frame to the UI. A frame
// is reusable only after the window has finished presenting its predecessor.
func (s *Surface) Present(p *Player) []byte {
	p.mu.Lock()
	img := p.pixels
	p.pixels = nil
	p.mu.Unlock()
	if img != nil {
		if old, ok := surfaces.LoadAndDelete(s.old[1]); ok {
			p.recycle(old.(*image.RGBA))
		}
		s.old[1], s.old[0] = s.old[0], s.key
		copy(s.key[:], frameMagic)
		rand.Read(s.key[len(frameMagic):])
		surfaces.Store(s.key, img)
	}
	if s.key[0] == 0 {
		return nil
	}
	return s.key[:]
}

func (s *Surface) Close() {
	for _, key := range [...]frameKey{s.key, s.old[0], s.old[1]} {
		surfaces.Delete(key)
	}
	*s = Surface{}
}

func (p *Player) recycle(img *image.RGBA) {
	if img != nil {
		select {
		case p.freeFrames <- img:
		default:
		}
	}
}

// FFmpeg emits a PAM header for each frame, including resolution changes.
func (p *Player) readSurfaces(r io.Reader, emit func(*image.RGBA) bool) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		var w, h int
		if _, err := fmt.Fscanf(br, "P7\nWIDTH %d\nHEIGHT %d\nDEPTH 4\nMAXVAL 255\nTUPLTYPE RGB_ALPHA\nENDHDR\n", &w, &h); err != nil || w <= 0 || h <= 0 || w > 3840 || h > 3840 || w*h > 3840*2160 {
			return
		}
		var img *image.RGBA
		select {
		case img = <-p.freeFrames:
		default:
		}
		if img == nil || img.Rect.Dx() != w || img.Rect.Dy() != h {
			img = image.NewRGBA(image.Rect(0, 0, w, h))
		}
		if _, err := io.ReadFull(br, img.Pix); err != nil || !emit(img) {
			return
		}
	}
}

package media

import (
	"bytes"
	"image"
	"testing"
)

// The window can draw a frame after newer ones arrive; it must not vanish.
func TestSurfaceKeepsRecentFrames(t *testing.T) {
	p := &Player{freeFrames: make(chan *image.RGBA, 3)}
	var s Surface
	defer s.Close()
	var keys [][]byte
	for i := range 4 {
		p.pixels = image.NewRGBA(image.Rect(0, 0, i+1, 1))
		keys = append(keys, append([]byte(nil), s.Present(p)...))
	}
	for i, key := range keys {
		_, _, err := image.Decode(bytes.NewReader(key))
		if gone := i == 0; (err != nil) != gone {
			t.Errorf("frame %d: decode error %v", i, err)
		}
	}
}

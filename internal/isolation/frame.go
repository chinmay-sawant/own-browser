package isolation

import (
	"errors"
	"fmt"
)

const (
	MaxFrameWidth  = 8192
	MaxFrameHeight = 8192
	MaxFrameBytes  = 64 << 20 // 64 MiB
	BytesPerPixel  = 4        // RGBA8
)

var (
	ErrInvalidFrame        = errors.New("isolation: invalid paint/pixel frame buffer")
	ErrStaleFrame          = errors.New("isolation: frame from stale tab or generation rejected")
	ErrFrameTooLarge       = errors.New("isolation: frame dimensions or byte length exceed limits")
	ErrFrameLengthMismatch = errors.New("isolation: frame pixel buffer length does not match dimensions")
)

// FrameBuffer is a paint/pixel buffer submitted by an untrusted renderer child
// that must be validated before the trusted shell accepts or blits it (P09.04).
type FrameBuffer struct {
	TabID      string
	Generation uint64
	Width      int
	Height     int
	Stride     int
	Format     string // Must be "RGBA8"
	Pixels     []byte
}

// ValidateFrameBuffer checks tab/generation binding, dimensions, stride, overflow,
// format, and exact byte length before the trusted shell touches Pixels (P09.04).
func ValidateFrameBuffer(fb FrameBuffer, expectedTabID string, expectedGen uint64) error {
	if fb.TabID != expectedTabID || fb.Generation != expectedGen || expectedGen == 0 {
		return fmt.Errorf("%w: got tab=%q gen=%d want tab=%q gen=%d",
			ErrStaleFrame, fb.TabID, fb.Generation, expectedTabID, expectedGen)
	}
	if fb.Format != "RGBA8" {
		return fmt.Errorf("%w: unsupported pixel format %q", ErrInvalidFrame, fb.Format)
	}
	if fb.Width <= 0 || fb.Height <= 0 {
		return fmt.Errorf("%w: non-positive dimensions %dx%d", ErrInvalidFrame, fb.Width, fb.Height)
	}
	if fb.Width > MaxFrameWidth || fb.Height > MaxFrameHeight {
		return fmt.Errorf("%w: dimensions %dx%d exceed %dx%d",
			ErrFrameTooLarge, fb.Width, fb.Height, MaxFrameWidth, MaxFrameHeight)
	}

	minStride := int64(fb.Width) * BytesPerPixel
	if int64(fb.Stride) < minStride {
		return fmt.Errorf("%w: stride %d < min %d", ErrInvalidFrame, fb.Stride, minStride)
	}
	expectedBytes := int64(fb.Stride) * int64(fb.Height)
	if expectedBytes <= 0 || expectedBytes > MaxFrameBytes {
		return fmt.Errorf("%w: total bytes %d exceeds max %d", ErrFrameTooLarge, expectedBytes, MaxFrameBytes)
	}
	if int64(len(fb.Pixels)) != expectedBytes {
		return fmt.Errorf("%w: got %d bytes, expected %d", ErrFrameLengthMismatch, len(fb.Pixels), expectedBytes)
	}
	return nil
}

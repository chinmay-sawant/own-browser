package render

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"

	"github.com/chinmay-sawant/ownframe"
)

// ImageLimits bounds accepted image byte size and decoded pixel dimensions.
type ImageLimits struct {
	MaxBytes  int64
	MaxWidth  int
	MaxHeight int
	MaxPixels int64
}

// DefaultImageLimits are the default byte and pixel limits for verified images.
var DefaultImageLimits = ImageLimits{
	MaxBytes:  4 << 20,
	MaxWidth:  4096,
	MaxHeight: 4096,
	MaxPixels: 16 << 20,
}

var (
	// ErrImageTooLarge reports an image payload exceeding ImageLimits.MaxBytes.
	ErrImageTooLarge = errors.New("image exceeds byte limit")
	// ErrImageDimensions reports image header dimensions outside ImageLimits.
	ErrImageDimensions = errors.New("image dimensions exceed limits")
	// ErrImageDecode reports corrupt, unsupported, or unreadable image data.
	ErrImageDecode = errors.New("image decode failed")
)

// VerifiedImage holds validated image bytes and their decoded dimensions.
type VerifiedImage struct {
	Bytes  []byte
	Width  int
	Height int
	Format string
}

// VerifyImage validates byte size, header dimensions, and full image decoding
// against limits before returning a cloned copy of the image bytes.
func VerifyImage(data []byte, limits ImageLimits) (VerifiedImage, error) {
	if int64(len(data)) > limits.MaxBytes {
		return VerifiedImage{}, fmt.Errorf("%w: %d bytes > limit %d", ErrImageTooLarge, len(data), limits.MaxBytes)
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return VerifiedImage{}, fmt.Errorf("%w: %w", ErrImageDecode, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		limits.MaxWidth <= 0 || limits.MaxHeight <= 0 || limits.MaxPixels <= 0 ||
		cfg.Width > limits.MaxWidth || cfg.Height > limits.MaxHeight ||
		int64(cfg.Width) > limits.MaxPixels/int64(cfg.Height) {
		return VerifiedImage{}, fmt.Errorf("%w: %dx%d exceeds limits (%dx%d, max %d pixels)",
			ErrImageDimensions, cfg.Width, cfg.Height, limits.MaxWidth, limits.MaxHeight, limits.MaxPixels)
	}

	var decoded image.Image
	switch format {
	case "png":
		decoded, err = png.Decode(bytes.NewReader(data))
	case "jpeg", "gif":
		decoded, _, err = image.Decode(bytes.NewReader(data))
	default:
		return VerifiedImage{}, fmt.Errorf("%w: unsupported format %q", ErrImageDecode, format)
	}
	if err != nil {
		return VerifiedImage{}, fmt.Errorf("%w: %w", ErrImageDecode, err)
	}
	bounds := decoded.Bounds()
	if bounds.Dx() != cfg.Width || bounds.Dy() != cfg.Height {
		return VerifiedImage{}, fmt.Errorf("%w: decoded dimensions %dx%d do not match header %dx%d",
			ErrImageDecode, bounds.Dx(), bounds.Dy(), cfg.Width, cfg.Height)
	}

	return VerifiedImage{
		Bytes:  bytes.Clone(data),
		Width:  cfg.Width,
		Height: cfg.Height,
		Format: format,
	}, nil
}

// ApplyImage registers a verified image on page under its exact HTML src string.
func ApplyImage(page *ownframe.Page, src string, img VerifiedImage) {
	page.SetImage(src, img.Bytes)
}

// UpdateDocument replaces the current static document on page without adding a
// history entry or clearing previously registered images.
func UpdateDocument(ctx context.Context, page *ownframe.Page, html string) error {
	return page.Load(ctx, html, ownframe.LoadOptions{
		StaticHTML:     true,
		ReplaceCurrent: true,
	})
}

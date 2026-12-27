package render

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"regexp"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
	_ "golang.org/x/image/webp"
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
// against limits before returning a cloned copy of the image bytes. SVG images
// are sanitized and rasterized into bounded PNG bytes.
func VerifyImage(data []byte, limits ImageLimits) (VerifiedImage, error) {
	if int64(len(data)) > limits.MaxBytes {
		return VerifiedImage{}, fmt.Errorf("%w: %d bytes > limit %d", ErrImageTooLarge, len(data), limits.MaxBytes)
	}
	if limits.MaxWidth <= 0 || limits.MaxHeight <= 0 || limits.MaxPixels <= 0 {
		return VerifiedImage{}, fmt.Errorf("%w: invalid limits (%dx%d, max %d pixels)",
			ErrImageDimensions, limits.MaxWidth, limits.MaxHeight, limits.MaxPixels)
	}

	if resource.LooksLikeSVG(data) {
		maxW := limits.MaxWidth
		if maxW > resource.DefaultMaxSVGDim {
			maxW = resource.DefaultMaxSVGDim
		}
		maxH := limits.MaxHeight
		if maxH > resource.DefaultMaxSVGDim {
			maxH = resource.DefaultMaxSVGDim
		}
		maxPx := limits.MaxPixels
		if maxPx > resource.DefaultMaxSVGPixels {
			maxPx = resource.DefaultMaxSVGPixels
		}
		pngBytes, w, h, err := resource.RasterizeSVG(data, resource.SVGRasterOptions{
			MaxWidth:  maxW,
			MaxHeight: maxH,
			MaxPixels: maxPx,
		})
		if err != nil {
			return VerifiedImage{}, fmt.Errorf("%w: %w", ErrImageDecode, err)
		}
		if int64(len(pngBytes)) > limits.MaxBytes {
			return VerifiedImage{}, fmt.Errorf("%w: rasterized SVG %d bytes > limit %d", ErrImageTooLarge, len(pngBytes), limits.MaxBytes)
		}
		return VerifiedImage{
			Bytes:  pngBytes,
			Width:  w,
			Height: h,
			Format: "svg",
		}, nil
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return VerifiedImage{}, fmt.Errorf("%w: %w", ErrImageDecode, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > limits.MaxWidth || cfg.Height > limits.MaxHeight ||
		int64(cfg.Width) > limits.MaxPixels/int64(cfg.Height) {
		return VerifiedImage{}, fmt.Errorf("%w: %dx%d exceeds limits (%dx%d, max %d pixels)",
			ErrImageDimensions, cfg.Width, cfg.Height, limits.MaxWidth, limits.MaxHeight, limits.MaxPixels)
	}

	var decoded image.Image
	switch format {
	case "png":
		decoded, err = png.Decode(bytes.NewReader(data))
	case "jpeg", "gif", "webp":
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

var dataImagePattern = regexp.MustCompile(`data:image/(?:png|jpeg|gif|webp|svg\+xml);base64,[A-Za-z0-9+/]+={0,2}`)

// RegisterDataImages registers every inline data: image in source on page. The
// renderer only paints images registered by name, data URIs included.
func RegisterDataImages(page *ownframe.Page, source string) {
	for _, uri := range dataImagePattern.FindAllString(source, -1) {
		data, err := base64.StdEncoding.DecodeString(uri[strings.IndexByte(uri, ',')+1:])
		if err != nil {
			continue
		}
		if img, err := VerifyImage(data, DefaultImageLimits); err == nil {
			page.SetImage(uri, img.Bytes)
		}
	}
}

// UpdateDocument replaces the current static document on page without adding a
// history entry or clearing previously registered images.
func UpdateDocument(ctx context.Context, page *ownframe.Page, html string) error {
	RegisterDataImages(page, html)
	return Replace(ctx, page, html)
}

// Replace swaps the static document on page. A panic in layout comes
// back as an error.
func Replace(ctx context.Context, page *ownframe.Page, html string) (err error) {
	defer resource.Recover("page layout", &err)
	return page.Load(ctx, normalizeHTML(html), ownframe.LoadOptions{
		StaticHTML:     true,
		ReplaceCurrent: true,
	})
}

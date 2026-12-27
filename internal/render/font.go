package render

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/chinmay-sawant/blinkless/css"
	"github.com/chinmay-sawant/skialess/ebiten/replay"
	"golang.org/x/image/font/sfnt"
)

// MaxFontBytes is the default per-font download and validation byte budget (2 MiB).
const MaxFontBytes int64 = 2 << 20

var (
	// ErrFontTooLarge reports that a font payload exceeds the configured byte limit.
	ErrFontTooLarge = errors.New("render: font exceeds byte limit")
	// ErrFontFormat reports that a font payload does not match a recognized font signature.
	ErrFontFormat = errors.New("render: unsupported font format")
	// ErrFontInvalid reports that a recognized font container failed decoding or SFNT validation.
	ErrFontInvalid = errors.New("render: invalid font data")
)

// FontFormat identifies the container format of a verified font payload.
type FontFormat string

const (
	FontWOFF2 FontFormat = "woff2"
	FontTTF   FontFormat = "ttf"
	FontOTF   FontFormat = "otf"
	FontWOFF  FontFormat = "woff"
)

// VerifiedFont holds font bytes that passed size, signature, and structural validation.
type VerifiedFont struct {
	Bytes  []byte
	Format FontFormat
}

// VerifyFont enforces maxBytes, sniffs the font container signature, and validates
// the font payload before returning a defensive copy.
// When maxBytes <= 0, MaxFontBytes is used.
func VerifyFont(data []byte, maxBytes int64) (VerifiedFont, error) {
	limit := maxBytes
	if limit <= 0 {
		limit = MaxFontBytes
	}
	if int64(len(data)) > limit {
		return VerifiedFont{}, fmt.Errorf("%w: %d bytes exceeds limit %d", ErrFontTooLarge, len(data), limit)
	}

	format, ok := sniffFontFormat(data)
	if !ok {
		return VerifiedFont{}, ErrFontFormat
	}

	switch format {
	case FontWOFF2:
		decoded, err := css.DecodeWOFF2(data)
		if err != nil {
			return VerifiedFont{}, fmt.Errorf("%w: decode woff2: %v", ErrFontInvalid, err)
		}
		if err := validateSFNT(decoded); err != nil {
			return VerifiedFont{}, err
		}
	case FontTTF, FontOTF:
		if err := validateSFNT(data); err != nil {
			return VerifiedFont{}, err
		}
	case FontWOFF:
		if err := validateWOFF1Header(data); err != nil {
			return VerifiedFont{}, err
		}
	default:
		return VerifiedFont{}, ErrFontFormat
	}

	return VerifiedFont{
		Bytes:  slices.Clone(data),
		Format: format,
	}, nil
}

func sniffFontFormat(data []byte) (FontFormat, bool) {
	if len(data) < 4 {
		return "", false
	}
	switch string(data[:4]) {
	case "wOF2":
		return FontWOFF2, true
	case "\x00\x01\x00\x00", "true":
		return FontTTF, true
	case "OTTO":
		return FontOTF, true
	case "wOFF":
		return FontWOFF, true
	default:
		return "", false
	}
}

func validateSFNT(data []byte) error {
	if _, err := sfnt.Parse(data); err != nil {
		return fmt.Errorf("%w: parse sfnt: %v", ErrFontInvalid, err)
	}
	if err := replay.ValidateUserFont(data); err != nil {
		return fmt.Errorf("%w: font policy: %v", ErrFontInvalid, err)
	}
	return nil
}

func validateWOFF1Header(data []byte) error {
	const woffHeaderSize = 44
	if len(data) < woffHeaderSize {
		return fmt.Errorf("%w: truncated woff header", ErrFontInvalid)
	}
	flavor := string(data[4:8])
	if flavor != "\x00\x01\x00\x00" && flavor != "OTTO" && flavor != "true" {
		return fmt.Errorf("%w: invalid woff flavor", ErrFontInvalid)
	}
	declaredLen := binary.BigEndian.Uint32(data[8:12])
	numTables := binary.BigEndian.Uint16(data[12:14])
	reserved := binary.BigEndian.Uint16(data[14:16])
	totalSfntSize := binary.BigEndian.Uint32(data[16:20])
	if int(declaredLen) != len(data) || numTables == 0 || reserved != 0 || totalSfntSize == 0 {
		return fmt.Errorf("%w: malformed woff header", ErrFontInvalid)
	}
	if int64(totalSfntSize) > MaxFontBytes {
		return fmt.Errorf("%w: woff expanded size %d exceeds limit", ErrFontInvalid, totalSfntSize)
	}
	return nil
}

// FontDataURI encodes a verified font as an inline data: URI when supported by
// ownframe@v0.0.17 / blinkless@v0.2.2 in-process @font-face loading.
//
// In ownframe@v0.0.17, only data:font/woff2;base64,... is decoded in-process by
// blinkless; non-WOFF2 formats (TTF, OTF, WOFF1) return ("", false) because
// ownframe@v0.0.17 exposes no public Page.SetFont or css.Options.Fetch/FontPaths API.
func FontDataURI(f VerifiedFont) (string, bool) {
	if f.Format != FontWOFF2 || len(f.Bytes) == 0 {
		return "", false
	}
	return "data:font/woff2;base64," + base64.StdEncoding.EncodeToString(f.Bytes), true
}

// FontRejection records one rejected font resource and its validation or load error.
type FontRejection struct {
	URL string
	Err error
}

// FontDiagnostics tracks rejected font resources for a document so each rejected
// URL/key is recorded at most once.
type FontDiagnostics struct {
	mu         sync.Mutex
	seen       map[string]struct{}
	rejections []FontRejection
}

// RecordRejection records resourceURL and err if resourceURL has not already been
// recorded. It returns true when a new rejection entry is added.
func (d *FontDiagnostics) RecordRejection(resourceURL string, err error) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.seen == nil {
		d.seen = make(map[string]struct{})
	}
	if _, exists := d.seen[resourceURL]; exists {
		return false
	}
	d.seen[resourceURL] = struct{}{}
	d.rejections = append(d.rejections, FontRejection{URL: resourceURL, Err: err})
	return true
}

// Rejections returns a copy of the unique rejected font resources in recording order.
func (d *FontDiagnostics) Rejections() []FontRejection {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.rejections)
}

// Has reports whether resourceURL has already been recorded as rejected.
func (d *FontDiagnostics) Has(resourceURL string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.seen[resourceURL]
	return ok
}

// Len returns the number of unique rejected font resources recorded.
func (d *FontDiagnostics) Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.rejections)
}

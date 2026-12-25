package resource

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/net/html/charset"
)

// ErrInvalidDataURI indicates a syntactically invalid data: URI or payload.
var ErrInvalidDataURI = errors.New("invalid data URI")

// DefaultMaxDataURIBytes is a sensible default upper bound for inline data: URIs (2 MiB).
const DefaultMaxDataURIBytes = 2 << 20

var allowedDataURIMIMEs = map[string]struct{}{
	"image/png":     {},
	"image/jpeg":    {},
	"image/webp":    {},
	"image/gif":     {},
	"image/svg+xml": {},
}

// DecodeDataURI decodes a data: URI for allowed image MIME types (PNG, JPEG,
// WebP, GIF, SVG) with strict byte limits. It supports both base64 and
// percent-encoded payloads, handles charset parameters, rejects malformed or
// disallowed MIME types, and sanitizes image/svg+xml payloads.
func DecodeDataURI(raw string, maxBytes int) (mimeType string, data []byte, err error) {
	if maxBytes < 0 {
		return "", nil, fmt.Errorf("%w: negative byte limit %d", ErrInvalidDataURI, maxBytes)
	}

	s := strings.TrimSpace(raw)
	if len(s) < 5 || !strings.EqualFold(s[:5], "data:") {
		return "", nil, fmt.Errorf("%w: missing data: scheme", ErrInvalidDataURI)
	}
	rest := s[5:]
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return "", nil, fmt.Errorf("%w: missing comma separator", ErrInvalidDataURI)
	}

	meta := rest[:comma]
	payload := rest[comma+1:]

	mediaType, charsetParam, isBase64, err := parseDataURIMeta(meta)
	if err != nil {
		return "", nil, err
	}
	if _, ok := allowedDataURIMIMEs[mediaType]; !ok {
		return "", nil, fmt.Errorf("%w: %s", ErrAssetMIME, mediaType)
	}

	if isBase64 {
		data, err = decodeBase64Bounded(payload, maxBytes)
		if err != nil {
			return "", nil, err
		}
	} else {
		data, err = decodePercentBounded(payload, maxBytes)
		if err != nil {
			return "", nil, err
		}
	}

	if charsetParam != "" {
		enc, name := charset.Lookup(charsetParam)
		if enc == nil || name == "replacement" {
			return "", nil, fmt.Errorf("%w: unsupported charset %q", ErrCharset, charsetParam)
		}
		if mediaType == "image/svg+xml" {
			data, err = decodeTextBytes(data, charsetParam, int64(maxBytes))
			if err != nil {
				return "", nil, err
			}
		}
	}

	if mediaType == "image/svg+xml" {
		data, err = SanitizeSVG(data)
		if err != nil {
			return "", nil, err
		}
		if len(data) > maxBytes {
			return "", nil, ErrAssetTooLarge
		}
	}

	return mediaType, data, nil
}

func parseDataURIMeta(meta string) (mediaType string, charsetParam string, isBase64 bool, err error) {
	meta = strings.TrimSpace(meta)
	if meta == "" {
		// RFC 2397 default media type is text/plain;charset=US-ASCII.
		return "text/plain", "us-ascii", false, nil
	}

	parts := strings.Split(meta, ";")
	first := strings.ToLower(strings.TrimSpace(parts[0]))
	if first == "" {
		// e.g. data:;base64,... defaults to text/plain per RFC 2397.
		mediaType = "text/plain"
	} else {
		if !isValidMIMEType(first) {
			return "", "", false, fmt.Errorf("%w: malformed media type %q", ErrInvalidDataURI, first)
		}
		mediaType = first
	}

	params := parts[1:]
	if len(params) > 0 && strings.EqualFold(strings.TrimSpace(params[len(params)-1]), "base64") {
		isBase64 = true
		params = params[:len(params)-1]
	}

	for _, p := range params {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.EqualFold(p, "base64") {
			return "", "", false, fmt.Errorf("%w: misplaced base64 token", ErrInvalidDataURI)
		}
		// Tolerate bare utf8 / utf-8 shorthand commonly used in SVG data URIs.
		if strings.EqualFold(p, "utf8") || strings.EqualFold(p, "utf-8") {
			charsetParam = "utf-8"
			continue
		}
		eq := strings.IndexByte(p, '=')
		if eq <= 0 {
			return "", "", false, fmt.Errorf("%w: malformed parameter %q", ErrInvalidDataURI, p)
		}
		k := strings.ToLower(strings.TrimSpace(p[:eq]))
		v := strings.TrimSpace(p[eq+1:])
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		if k == "charset" {
			if v == "" {
				return "", "", false, fmt.Errorf("%w: empty charset parameter", ErrInvalidDataURI)
			}
			charsetParam = v
		}
	}

	return mediaType, charsetParam, isBase64, nil
}

func isValidMIMEType(mt string) bool {
	slash := strings.IndexByte(mt, '/')
	if slash <= 0 || slash >= len(mt)-1 {
		return false
	}
	if strings.IndexByte(mt[slash+1:], '/') >= 0 {
		return false
	}
	for i := 0; i < len(mt); i++ {
		ch := mt[i]
		if ch == '/' {
			continue
		}
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '+' || ch == '.' || ch == '_') {
			return false
		}
	}
	return true
}

func decodeBase64Bounded(payload string, maxBytes int) ([]byte, error) {
	// Strip ASCII whitespace per WHATWG Fetch data: URL processing.
	var cleaned strings.Builder
	cleaned.Grow(len(payload))
	for i := 0; i < len(payload); i++ {
		switch payload[i] {
		case ' ', '\t', '\n', '\r', '\f':
			continue
		default:
			cleaned.WriteByte(payload[i])
		}
	}
	raw := cleaned.String()
	if len(raw) == 0 {
		return []byte{}, nil
	}
	if maxBytes == 0 {
		return nil, ErrAssetTooLarge
	}

	// Quick lower-bound check on decoded length before allocating.
	// Every 4 base64 chars produce 3 bytes (minus up to 2 padding bytes).
	minDecoded := (len(raw) / 4) * 3
	if len(raw)%4 != 0 {
		minDecoded += (len(raw) % 4) * 3 / 4
	}
	if minDecoded-2 > maxBytes {
		return nil, ErrAssetTooLarge
	}

	var (
		out []byte
		err error
	)
	if len(raw)%4 == 0 && strings.ContainsRune(raw, '=') {
		out, err = base64.StdEncoding.DecodeString(raw)
	} else if !strings.ContainsRune(raw, '=') {
		out, err = base64.RawStdEncoding.DecodeString(raw)
	} else {
		return nil, fmt.Errorf("%w: invalid base64 padding", ErrInvalidDataURI)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDataURI, err)
	}
	if len(out) > maxBytes {
		return nil, ErrAssetTooLarge
	}
	return out, nil
}

func decodePercentBounded(payload string, maxBytes int) ([]byte, error) {
	capHint := len(payload)
	if capHint > maxBytes {
		capHint = maxBytes
	}
	out := make([]byte, 0, capHint)
	for i := 0; i < len(payload); i++ {
		var b byte
		if payload[i] == '%' {
			if i+2 >= len(payload) {
				return nil, fmt.Errorf("%w: truncated percent-encoding", ErrInvalidDataURI)
			}
			hi, ok1 := unhex(payload[i+1])
			lo, ok2 := unhex(payload[i+2])
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("%w: invalid percent-encoding %%%c%c", ErrInvalidDataURI, payload[i+1], payload[i+2])
			}
			b = (hi << 4) | lo
			i += 2
		} else {
			b = payload[i]
		}
		if len(out) >= maxBytes {
			return nil, ErrAssetTooLarge
		}
		out = append(out, b)
	}
	return out, nil
}

func unhex(ch byte) (byte, bool) {
	switch {
	case ch >= '0' && ch <= '9':
		return ch - '0', true
	case ch >= 'a' && ch <= 'f':
		return ch - 'a' + 10, true
	case ch >= 'A' && ch <= 'F':
		return ch - 'A' + 10, true
	default:
		return 0, false
	}
}

// SanitizeSVG parses an SVG XML payload and strips <script>, <foreignObject>,
// on* event handler attributes, dangerous href values (javascript:/vbscript:/data:text/html),
// XML directives (DOCTYPE/ENTITY), and processing instructions.
func SanitizeSVG(svg []byte) ([]byte, error) {
	if len(bytes.TrimSpace(svg)) == 0 {
		return nil, fmt.Errorf("%w: empty SVG payload", ErrInvalidDataURI)
	}

	dec := xml.NewDecoder(bytes.NewReader(svg))
	dec.Strict = true
	dec.Entity = map[string]string{}

	var (
		out       bytes.Buffer
		skipDepth int
		hasRoot   bool
		stack     []xml.Name
	)
	out.Grow(len(svg))

	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: invalid SVG XML: %v", ErrInvalidDataURI, err)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name)
			if skipDepth > 0 {
				skipDepth++
				continue
			}
			localLower := strings.ToLower(t.Name.Local)
			if localLower == "script" || localLower == "foreignobject" {
				skipDepth = 1
				continue
			}
			hasRoot = true
			out.WriteByte('<')
			writeXMLName(&out, t.Name)
			for _, attr := range t.Attr {
				if isUnsafeSVGAttr(attr) {
					continue
				}
				out.WriteByte(' ')
				writeXMLName(&out, attr.Name)
				out.WriteString(`="`)
				if err := xml.EscapeText(&out, []byte(attr.Value)); err != nil {
					return nil, err
				}
				out.WriteByte('"')
			}
			out.WriteByte('>')

		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1] != t.Name {
				return nil, fmt.Errorf("%w: mismatched SVG closing tag </%s>", ErrInvalidDataURI, t.Name.Local)
			}
			stack = stack[:len(stack)-1]
			if skipDepth > 0 {
				skipDepth--
				continue
			}
			out.WriteString("</")
			writeXMLName(&out, t.Name)
			out.WriteByte('>')

		case xml.CharData:
			if skipDepth > 0 {
				continue
			}
			if err := xml.EscapeText(&out, t); err != nil {
				return nil, err
			}

		case xml.Comment, xml.ProcInst, xml.Directive:
			// Strip comments, processing instructions, and DOCTYPE/ENTITY directives.
			continue
		}
	}

	if len(stack) != 0 {
		return nil, fmt.Errorf("%w: unclosed SVG tag <%s>", ErrInvalidDataURI, stack[len(stack)-1].Local)
	}
	if !hasRoot {
		return nil, fmt.Errorf("%w: SVG contains no elements", ErrInvalidDataURI)
	}
	return out.Bytes(), nil
}

func writeXMLName(w *bytes.Buffer, name xml.Name) {
	if name.Space != "" {
		w.WriteString(name.Space)
		w.WriteByte(':')
	}
	w.WriteString(name.Local)
}

func isUnsafeSVGAttr(attr xml.Attr) bool {
	local := strings.ToLower(attr.Name.Local)
	if strings.HasPrefix(local, "on") && len(local) > 2 {
		return true
	}
	if local == "href" {
		val := strings.ToLower(strings.TrimSpace(attr.Value))
		if strings.HasPrefix(val, "javascript:") ||
			strings.HasPrefix(val, "vbscript:") ||
			strings.HasPrefix(val, "data:text/html") {
			return true
		}
	}
	return false
}

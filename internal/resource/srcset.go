package resource

import (
	"math"
	"strconv"
	"strings"
)

const (
	// DefaultViewportWidth is the default desktop viewport width used when
	// evaluating responsive images and media queries without an explicit width.
	DefaultViewportWidth = 1280
	// DefaultDPR is the default device pixel ratio.
	DefaultDPR = 1.0
)

type srcsetCandidate struct {
	url     string
	width   int     // >0 when width descriptor (w) is used
	density float64 // >0 when density descriptor (x) is used (default 1.0)
}

// SelectSrcset parses an HTML srcset attribute per the HTML Living Standard
// microsyntax (including URLs containing commas such as CDN transform paths)
// and returns the best candidate URL for viewportWidth and dpr.
func SelectSrcset(srcset string, viewportWidth int, dpr float64) string {
	candidates := parseSrcset(srcset)
	if len(candidates) == 0 {
		return ""
	}
	if viewportWidth <= 0 {
		viewportWidth = DefaultViewportWidth
	}
	if dpr <= 0 || math.IsNaN(dpr) || math.IsInf(dpr, 0) {
		dpr = DefaultDPR
	}

	hasWidth := false
	for _, c := range candidates {
		if c.width > 0 {
			hasWidth = true
			break
		}
	}

	if hasWidth {
		target := float64(viewportWidth) * dpr
		bestIdx := -1
		largestIdx := -1
		for i, c := range candidates {
			w := c.width
			if w <= 0 {
				continue
			}
			if largestIdx < 0 || w > candidates[largestIdx].width {
				largestIdx = i
			}
			if float64(w) >= target {
				if bestIdx < 0 || w < candidates[bestIdx].width {
					bestIdx = i
				}
			}
		}
		if bestIdx >= 0 {
			return candidates[bestIdx].url
		}
		if largestIdx >= 0 {
			return candidates[largestIdx].url
		}
	}

	// Density descriptor selection.
	bestIdx := -1
	largestIdx := -1
	for i, c := range candidates {
		d := c.density
		if d <= 0 {
			continue
		}
		if largestIdx < 0 || d > candidates[largestIdx].density {
			largestIdx = i
		}
		if d >= dpr {
			if bestIdx < 0 || d < candidates[bestIdx].density {
				bestIdx = i
			}
		}
	}
	if bestIdx >= 0 {
		return candidates[bestIdx].url
	}
	if largestIdx >= 0 {
		return candidates[largestIdx].url
	}
	return ""
}

// parseSrcset implements the HTML Living Standard "parsing a srcset attribute"
// algorithm, properly handling commas embedded inside candidate URLs.
func parseSrcset(input string) []srcsetCandidate {
	var out []srcsetCandidate
	n := len(input)
	i := 0

	for i < n {
		// 1. Skip leading ASCII whitespace and commas.
		for i < n && (isASCIIWhitespace(input[i]) || input[i] == ',') {
			i++
		}
		if i >= n {
			break
		}

		// 2. Collect URL until ASCII whitespace.
		urlStart := i
		for i < n && !isASCIIWhitespace(input[i]) {
			i++
		}
		rawURL := input[urlStart:i]

		// 3. If URL ends with one or more commas, strip them and treat candidate
		// as having no descriptor (default 1x).
		if strings.HasSuffix(rawURL, ",") {
			rawURL = strings.TrimRight(rawURL, ",")
			if rawURL != "" {
				out = append(out, srcsetCandidate{url: rawURL, density: 1.0})
			}
			continue
		}

		// 4. Otherwise, collect descriptor string until unparenthesized comma or EOF.
		descStart := i
		parenDepth := 0
		for i < n {
			ch := input[i]
			if ch == '(' {
				parenDepth++
			} else if ch == ')' && parenDepth > 0 {
				parenDepth--
			} else if ch == ',' && parenDepth == 0 {
				break
			}
			i++
		}
		descStr := strings.TrimSpace(input[descStart:i])
		if i < n && input[i] == ',' {
			i++
		}

		if rawURL == "" {
			continue
		}

		cand, ok := parseSrcsetCandidate(rawURL, descStr)
		if ok {
			out = append(out, cand)
		}
	}

	return out
}

func parseSrcsetCandidate(rawURL, descStr string) (srcsetCandidate, bool) {
	if descStr == "" {
		return srcsetCandidate{url: rawURL, density: 1.0}, true
	}

	var (
		hasWidth   bool
		hasDensity bool
		width      int
		density    float64
	)

	for tok := range strings.FieldsSeq(descStr) {
		if len(tok) < 2 {
			return srcsetCandidate{}, false
		}
		last := tok[len(tok)-1]
		numPart := tok[:len(tok)-1]
		switch last {
		case 'w', 'W':
			if hasWidth || hasDensity {
				return srcsetCandidate{}, false
			}
			w, err := strconv.Atoi(numPart)
			if err != nil || w <= 0 {
				return srcsetCandidate{}, false
			}
			hasWidth = true
			width = w
		case 'x', 'X':
			if hasWidth || hasDensity {
				return srcsetCandidate{}, false
			}
			d, err := strconv.ParseFloat(numPart, 64)
			if err != nil || d <= 0 || math.IsNaN(d) || math.IsInf(d, 0) {
				return srcsetCandidate{}, false
			}
			hasDensity = true
			density = d
		default:
			// Unknown or invalid descriptor (e.g. height descriptor 'h').
			return srcsetCandidate{}, false
		}
	}

	if hasWidth {
		return srcsetCandidate{url: rawURL, width: width}, true
	}
	if hasDensity {
		return srcsetCandidate{url: rawURL, density: density}, true
	}
	return srcsetCandidate{url: rawURL, density: 1.0}, true
}

func isASCIIWhitespace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f'
}

// ResolveImageSource picks the single URL an <img> displays. src acts as an
// implicit 1x candidate when srcset uses density descriptors, per the HTML
// standard. Discovery and document sanitizing both call this so the URL that is
// fetched is exactly the URL written into the rendered document.
func ResolveImageSource(src, srcset string, viewportWidth int, dpr float64) string {
	src = strings.TrimSpace(src)
	srcset = strings.TrimSpace(srcset)
	if srcset == "" {
		return src
	}
	hasWidth := false
	for _, c := range parseSrcset(srcset) {
		if c.width > 0 {
			hasWidth = true
			break
		}
	}
	if !hasWidth && src != "" {
		srcset += ", " + src + " 1x"
	}
	if chosen := SelectSrcset(srcset, viewportWidth, dpr); chosen != "" {
		return chosen
	}
	return src
}

// SelectPictureSource returns the srcset candidate of a <picture><source>
// element, or "" when its type or media condition rules it out.
func SelectPictureSource(typ, media, srcset string, viewportWidth int, dpr float64) string {
	if typ = strings.TrimSpace(typ); typ != "" && !isSupportedPictureType(typ) {
		return ""
	}
	if media = strings.TrimSpace(media); media != "" && !EvalMediaQuery(media, viewportWidth, "light") {
		return ""
	}
	return SelectSrcset(strings.TrimSpace(srcset), viewportWidth, dpr)
}

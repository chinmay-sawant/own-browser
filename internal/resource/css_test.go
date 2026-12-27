package resource

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestParseCSSImportAndURLResolution(t *testing.T) {
	// P03.02: redirect first.css -> /theme/base.css importing parts/type.css referencing ../face.woff2.
	c := NewClientWithTransport(fixture(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/assets/first.css":
			return reply(req, 302, http.Header{"Location": {"/theme/base.css"}}, ""), nil
		case "/theme/base.css":
			return reply(req, 200, http.Header{"Content-Type": {"text/css"}}, `@import "parts/type.css";
/* @import "commented.css"; */
.note { content: "@import 'in-string.css'; url(in-string.png)"; }
#label { color: #b42318; }`), nil
		case "/theme/parts/type.css":
			return reply(req, 200, http.Header{"Content-Type": {"text/css"}}, `@font-face {
  font-family: "Reader";
  src: url("../face.woff2") format("woff2"), url(data:font/woff2;base64,AAAA);
}
.icon { background: url(#local-filter); }`), nil
		default:
			return reply(req, 404, http.Header{"Content-Type": {"text/plain"}}, "missing"), nil
		}
	}))

	firstResp, err := c.FetchAsset(t.Context(), target(t, "https://a.test/assets/first.css"), KindStylesheet, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if firstResp.URL.String() != "https://a.test/theme/base.css" {
		t.Fatalf("final URL = %v", firstResp.URL)
	}

	baseInfo := ParseCSS(string(firstResp.Body), firstResp.URL)
	if len(baseInfo.Imports) != 1 {
		t.Fatalf("imports = %+v, want 1", baseInfo.Imports)
	}
	if baseInfo.Imports[0].URL.String() != "https://a.test/theme/parts/type.css" {
		t.Fatalf("import URL = %v", baseInfo.Imports[0].URL)
	}
	if len(baseInfo.URLs) != 0 {
		t.Fatalf("unexpected url() matches in base.css: %+v", baseInfo.URLs)
	}

	typeResp, err := c.FetchAsset(t.Context(), baseInfo.Imports[0].URL, KindStylesheet, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	typeInfo := ParseCSS(string(typeResp.Body), typeResp.URL)
	if len(typeInfo.URLs) != 1 {
		t.Fatalf("urls = %+v, want 1 (ignoring data: and #fragment)", typeInfo.URLs)
	}
	if typeInfo.URLs[0].URL.String() != "https://a.test/theme/face.woff2" {
		t.Fatalf("font URL = %v, want https://a.test/theme/face.woff2", typeInfo.URLs[0].URL)
	}
}

func TestParseCSSImportForms(t *testing.T) {
	css := `@import url("a.css");
@import url(b.css) screen and (min-width: 400px);
@import 'c.css';`
	info := ParseCSS(css, target(t, "https://a.test/css/site.css"))
	if len(info.Imports) != 3 {
		t.Fatalf("imports = %+v, want 3", info.Imports)
	}
	want := []string{
		"https://a.test/css/a.css",
		"https://a.test/css/b.css",
		"https://a.test/css/c.css",
	}
	for i, w := range want {
		if info.Imports[i].URL.String() != w {
			t.Fatalf("import[%d] = %v, want %s", i, info.Imports[i].URL, w)
		}
	}
	if len(info.URLs) != 0 {
		t.Fatalf("import url() should not be duplicated in URLs: %+v", info.URLs)
	}
}

func TestRewriteCSS(t *testing.T) {
	base := target(t, "https://a.test/theme/parts/type.css")
	css := `@import "extra.css";
@font-face {
  src: url("../face.woff2"), url("https://unpolicied.test/evil.woff2"), url("data:font/woff2;base64,OK");
}`
	got := RewriteCSS(css, base, func(resolved *url.URL) (string, bool) {
		if resolved.String() == "https://a.test/theme/face.woff2" {
			return "data:font/woff2;base64,INLINE", true
		}
		return "", false
	})
	if strings.Contains(got, "@import") {
		t.Fatalf("@import was not stripped: %s", got)
	}
	if !strings.Contains(got, `url("data:font/woff2;base64,INLINE")`) {
		t.Fatalf("expected rewritten data URL: %s", got)
	}
	if strings.Contains(got, "unpolicied.test") {
		t.Fatalf("unpolicied URL leaked: %s", got)
	}
	if !strings.Contains(got, `url("data:font/woff2;base64,OK")`) {
		t.Fatalf("existing data URL was altered: %s", got)
	}
}

func TestStylesheetSlotsCycleAndDepth(t *testing.T) {
	// P03.02: cyclic import returns ErrImportCycle naming the cycle.
	t.Run("cycle", func(t *testing.T) {
		aURL := target(t, "https://a.test/a.css")
		bURL := target(t, "https://a.test/b.css")
		slots := NewStylesheetSlots([]StyleSlotSpec{{Order: 0, Href: "a.css", URL: aURL}})

		children, err := slots.Complete(0, aURL, `@import "b.css";`)
		if err != nil || len(children) != 1 {
			t.Fatalf("complete a.css: children=%+v err=%v", children, err)
		}
		_, err = slots.Complete(children[0].ID, bURL, `@import "a.css";`)
		if !errors.Is(err, ErrImportCycle) {
			t.Fatalf("err = %v, want ErrImportCycle", err)
		}
		if !strings.Contains(err.Error(), "a.css") || !strings.Contains(err.Error(), "b.css") {
			t.Fatalf("cycle diagnostic missing URLs: %v", err)
		}
	})

	// P03.02: depth == MaxImportDepth succeeds, depth > MaxImportDepth returns ErrImportDepth.
	t.Run("depth limit", func(t *testing.T) {
		rootURL := target(t, "https://a.test/s0.css")
		slots := NewStylesheetSlots([]StyleSlotSpec{{Order: 0, Href: "s0.css", URL: rootURL}})
		curID := 0
		curURL := rootURL
		for depth := 1; depth <= MaxImportDepth; depth++ {
			nextName := fmt.Sprintf("s%d.css", depth)
			children, err := slots.Complete(curID, curURL, fmt.Sprintf(`@import "%s";`, nextName))
			if err != nil {
				t.Fatalf("depth %d unexpected err: %v", depth, err)
			}
			curID = children[0].ID
			curURL = children[0].URL
		}
		_, err := slots.Complete(curID, curURL, `@import "too-deep.css";`)
		if !errors.Is(err, ErrImportDepth) {
			t.Fatalf("err = %v, want ErrImportDepth", err)
		}
	})
}

func TestEvalMediaQuery(t *testing.T) {
	tests := []struct {
		query  string
		vw     int
		scheme string
		want   bool
	}{
		{"", 1280, "light", true},
		{"all", 1280, "light", true},
		{"screen", 1280, "light", true},
		{"print", 1280, "light", false},
		{"not print", 1280, "light", true},
		{"not screen", 1280, "light", false},
		{"only screen and (min-width: 768px)", 1280, "light", true},
		{"screen and (min-width: 1400px)", 1280, "light", false},
		{"screen and (max-width: 768px)", 1280, "light", false},
		{"screen and (max-width: 768px)", 640, "light", true},
		{"(min-width: 48em)", 768, "light", true},
		{"(min-width: 48em)", 767, "light", false},
		{"(width >= 1024px)", 1280, "light", true},
		{"(600px <= width <= 1280px)", 1024, "light", true},
		{"(600px <= width <= 1000px)", 1280, "light", false},
		{"(prefers-color-scheme: light)", 1280, "light", true},
		{"(prefers-color-scheme: dark)", 1280, "light", false},
		{"(prefers-color-scheme: dark)", 1280, "dark", true},
		{"print, screen and (min-width: 1000px)", 1280, "light", true},
		{"print, screen and (max-width: 500px)", 1280, "light", false},
	}

	for _, tc := range tests {
		if got := EvalMediaQuery(tc.query, tc.vw, tc.scheme); got != tc.want {
			t.Fatalf("EvalMediaQuery(%q, %d, %q) = %v, want %v", tc.query, tc.vw, tc.scheme, got, tc.want)
		}
	}
}

func TestFilterMediaCSS(t *testing.T) {
	css := `
@import "base.css";
@import "print.css" print;
@import "wide.css" screen and (min-width: 1024px);
body { color: #111; }
@media print {
  .nav { display: none; }
}
@media screen and (min-width: 768px) {
  .layout { display: flex; }
  @media (prefers-color-scheme: dark) {
    .layout { background: #000; }
  }
  @media (prefers-color-scheme: light) {
    .layout { background: #fff; }
  }
}
@media screen and (max-width: 600px) {
  .mobile-only { display: block; }
}
.literal { content: "@media print { .keep { color: red; } }"; }
`

	got := FilterMediaCSS(css, 1280, "light")

	for _, want := range []string{
		`@import "base.css";`,
		`@import "wide.css" screen and (min-width: 1024px);`,
		`body { color: #111; }`,
		`.layout { display: flex; }`,
		`.layout { background: #fff; }`,
		`content: "@media print { .keep { color: red; } }"`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("filtered CSS missing %q:\n%s", want, got)
		}
	}

	for _, drop := range []string{
		`print.css`,
		`.nav { display: none; }`,
		`.layout { background: #000; }`,
		`.mobile-only`,
	} {
		if strings.Contains(got, drop) {
			t.Fatalf("filtered CSS should have dropped %q:\n%s", drop, got)
		}
	}
}

func TestRewriteCSSDataURIs(t *testing.T) {
	base := target(t, "https://a.test/css/site.css")
	css := `
.icon-svg { background-image: url("data:image/svg+xml,<svg onload='alert(1)'><script>x()</script><circle r='4'/></svg>"); }
.icon-bad { background-image: url("data:text/html,<script>alert(1)</script>"); }
.icon-mask { mask-image: url("data:application/javascript,alert(1)"); }
.icon-png { background-image: url("data:image/png;base64,iVBORw0KGgo="); }
.rel-img { background-image: url("../img/hero.png"); }
`
	got := RewriteCSS(css, base, func(resolved *url.URL) (string, bool) {
		if resolved.String() == "https://a.test/img/hero.png" {
			return "data:image/png;base64,HERO", true
		}
		return "", false
	})

	if strings.Contains(got, "alert(1)") || strings.Contains(got, "text/html") || strings.Contains(got, "application/javascript") {
		t.Fatalf("unsafe data URI leaked into rewritten CSS:\n%s", got)
	}
	if !strings.Contains(got, `mask-image: none;`) {
		t.Fatalf("expected mask-image to neutralize to none:\n%s", got)
	}
	if !strings.Contains(got, `url("data:image/png;base64,iVBORw0KGgo=")`) {
		t.Fatalf("valid PNG data URI should be preserved:\n%s", got)
	}
	if !strings.Contains(got, `url("data:image/png;base64,HERO")`) {
		t.Fatalf("relative URL should be resolved and rewritten:\n%s", got)
	}
	if !strings.Contains(got, `url("data:image/svg+xml;base64,`) {
		t.Fatalf("expected sanitized SVG data URI to be re-encoded:\n%s", got)
	}
}

func TestNestedImportMediaAndRelativeURLs(t *testing.T) {
	rootURL := target(t, "https://a.test/static/css/app.css")
	subURL := target(t, "https://a.test/static/css/components/card.css")

	info := ParseCSS(`@import "components/card.css" screen and (min-width: 768px);`, rootURL)
	if len(info.Imports) != 1 {
		t.Fatalf("imports = %+v, want 1", info.Imports)
	}
	if info.Imports[0].URL.String() != subURL.String() {
		t.Fatalf("import URL = %v, want %v", info.Imports[0].URL, subURL)
	}
	if info.Imports[0].Media != "screen and (min-width: 768px)" {
		t.Fatalf("import Media = %q", info.Imports[0].Media)
	}

	subCSS := `@media screen and (min-width: 768px) { .card { background: url("../../img/bg.webp"); } }`
	subInfo := ParseCSS(subCSS, subURL)
	if len(subInfo.URLs) != 1 || subInfo.URLs[0].URL.String() != "https://a.test/static/img/bg.webp" {
		t.Fatalf("nested relative URL = %+v", subInfo.URLs)
	}
}

func TestRewriteCSSMaskImageSVGToIcon(t *testing.T) {
	t.Run("single rule with paired -webkit-mask-image and mask-image", func(t *testing.T) {
		css := `.vector-icon {
  width: 20px;
  height: 20px;
  background-color: #3366cc;
  -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='20' height='20' viewBox='0 0 20 20'%3E%3Ccircle cx='10' cy='10' r='8'/%3E%3C/svg%3E");
  mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='20' height='20' viewBox='0 0 20 20'%3E%3Ccircle cx='10' cy='10' r='8'/%3E%3C/svg%3E");
}`
		got := RewriteCSS(css, nil, nil)
		if strings.Contains(got, "data:image/svg+xml") {
			t.Fatalf("expected SVG mask-image to be converted to PNG data URI:\n%s", got)
		}
		if !strings.Contains(got, `background-image: url("data:image/png;base64,`) {
			t.Fatalf("expected background-image PNG data URI:\n%s", got)
		}
		if !strings.Contains(got, "background-repeat: no-repeat; background-size: contain; background-position: center; background-color: transparent !important; mask-image: none;") {
			t.Fatalf("expected icon background properties and mask-image: none:\n%s", got)
		}
		if strings.Contains(got, "background-color: #3366cc") {
			t.Fatalf("expected solid background-color to be cleared to transparent:\n%s", got)
		}
		// Paired -webkit-mask-image + mask-image should only emit one rasterized PNG.
		if count := strings.Count(got, "data:image/png;base64,"); count != 1 {
			t.Fatalf("expected 1 rasterized PNG for paired mask rules, got %d:\n%s", count, got)
		}
	})

	t.Run("background-color after mask-image is still cleared to transparent", func(t *testing.T) {
		css := `.icon {
  mask-image: url("data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' width='16' height='16'><rect x='2' y='2' width='12' height='12'/></svg>");
  background-color: #202122;
}`
		got := RewriteCSS(css, nil, nil)
		if strings.Contains(got, "#202122") {
			t.Fatalf("background-color after mask-image was not cleared:\n%s", got)
		}
		if !strings.Contains(got, "background-color: transparent") {
			t.Fatalf("expected background-color: transparent:\n%s", got)
		}
	})

	t.Run("split rules with currentColor base and per-icon mask-image", func(t *testing.T) {
		css := `.vector-icon { background-color: currentColor; width: 20px; height: 20px; }
.wikimedia-icon-search {
  -webkit-mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='20' height='20'%3E%3Cpath d='M12 2a8 8 0 100 16 8 8 0 000-16z'/%3E%3C/svg%3E");
  mask-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='20' height='20'%3E%3Cpath d='M12 2a8 8 0 100 16 8 8 0 000-16z'/%3E%3C/svg%3E");
}`
		got := RewriteCSS(css, nil, nil)
		if !strings.Contains(got, `background-image: url("data:image/png;base64,`) {
			t.Fatalf("expected split-rule icon to get PNG background-image:\n%s", got)
		}
		if !strings.Contains(got, "background-color: transparent !important; mask-image: none;") {
			t.Fatalf("expected split-rule icon to override base background-color with transparent:\n%s", got)
		}
	})
}

func TestExternalMaskIcons(t *testing.T) {
	base, _ := url.Parse("https://a.test/s.css")
	css := `.icon.used{mask-image:url(u.svg)}.icon.unused{mask-image:url(x.svg)}`
	icons := MaskIconURLs(css, base, map[string]bool{"icon": true, "used": true})
	if len(icons) != 1 || icons[0].String() != "https://a.test/u.svg" {
		t.Fatalf("icons = %v", icons)
	}
	svg := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"><path d="M0 0h4v4z"/></svg>`))
	out := RewriteCSS(css, base, func(u *url.URL) (string, bool) { return svg, u.Path == "/u.svg" })
	if !strings.Contains(out, `background-image: url("data:image/png;base64,`) || !strings.Contains(out, "transparent !important") {
		t.Fatalf("mask not converted: %s", out)
	}
}

func TestBackgroundSVGIconDiscovery(t *testing.T) {
	base, _ := url.Parse("https://a.test/s.css")
	css := `a.external{background-position:right;background-image:url(arrow.svg?v1)}a.external{background:url(photo.png)}`
	icons := MaskIconURLs(css, base, map[string]bool{"external": true})
	if len(icons) != 1 || icons[0].Path != "/arrow.svg" {
		t.Fatalf("icons = %v", icons)
	}
}

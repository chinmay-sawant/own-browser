package resource

import (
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

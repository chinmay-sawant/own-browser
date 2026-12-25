package resource

import (
	"testing"
)

func TestDiscoverHTMLFixtureC(t *testing.T) {
	doc := `<!doctype html>
<link rel="stylesheet" href="first.css">
<link rel="stylesheet" href="second.css">
<p id="label">Chapter list</p>
<img src="tile.png" width="32" height="32" alt="Green tile">
<img src="tile.png" width="32" height="32" alt="Second tile">
<p><a id="below" href="/notes/index.html">Notes</a></p>`

	got := DiscoverHTML(doc, target(t, "https://a.test/assets/index.html"))
	if len(got.Stylesheets) != 2 {
		t.Fatalf("stylesheets = %d, want 2", len(got.Stylesheets))
	}
	if got.Stylesheets[0].Order != 0 || got.Stylesheets[0].URL.String() != "https://a.test/assets/first.css" {
		t.Fatalf("sheet 0 = %+v", got.Stylesheets[0])
	}
	if got.Stylesheets[1].Order != 1 || got.Stylesheets[1].URL.String() != "https://a.test/assets/second.css" {
		t.Fatalf("sheet 1 = %+v", got.Stylesheets[1])
	}
	if len(got.Images) != 2 {
		t.Fatalf("images = %d, want 2", len(got.Images))
	}
	for i, img := range got.Images {
		if img.URL.String() != "https://a.test/assets/tile.png" || img.Width != 32 || img.Height != 32 {
			t.Fatalf("image %d = %+v", i, img)
		}
	}
}

func TestDiscoverHTMLIgnoresCommentsRawTextAndTemplate(t *testing.T) {
	// P03.01: commented tags and markup inside raw script/style text create zero requests.
	doc := `<!doctype html>
<head>
  <template><base href="/template-ignored/"><link rel="stylesheet" href="tpl.css"><img src="tpl.png"></template>
  <!-- <base href="/comment-ignored/"> -->
  <!-- <link rel="stylesheet" href="commented.css"> -->
  <!-- <img src="commented.png"> -->
  <!-- <script src="commented.js"></script> -->
  <base href="../theme/">
  <base href="/second-base-ignored/">
  <style>
    /* <link rel="stylesheet" href="inside-style.css"> <img src="inside-style.png"> */
    body { color: #17283b; }
  </style>
  <link rel="alternate StyleSheet" href="main.css">
  <script defer src="app.js" type="module"></script>
  <script>
    const html = '<link rel="stylesheet" href="in-script.css"><img src="in-script.png"><base href="/bad/">';
  </script>
</head>
<body>
  <img src="hero.png" width="120" height="-5">
  <img src="   ">
</body>`

	got := DiscoverHTML(doc, target(t, "https://a.test/book/index.html"))
	if got.BaseURL.String() != "https://a.test/theme/" {
		t.Fatalf("BaseURL = %v, want https://a.test/theme/", got.BaseURL)
	}
	if len(got.Stylesheets) != 2 {
		t.Fatalf("stylesheets = %+v, want 2 (inline + main.css)", got.Stylesheets)
	}
	if !got.Stylesheets[0].Inline || got.Stylesheets[0].Order != 0 {
		t.Fatalf("sheet 0 = %+v", got.Stylesheets[0])
	}
	if got.Stylesheets[1].Inline || got.Stylesheets[1].Order != 1 || got.Stylesheets[1].URL.String() != "https://a.test/theme/main.css" {
		t.Fatalf("sheet 1 = %+v", got.Stylesheets[1])
	}
	if len(got.Images) != 1 {
		t.Fatalf("images = %+v, want 1", got.Images)
	}
	if got.Images[0].URL.String() != "https://a.test/theme/hero.png" || got.Images[0].Width != 120 || got.Images[0].Height != 0 {
		t.Fatalf("image 0 = %+v", got.Images[0])
	}
	if len(got.Scripts) != 2 {
		t.Fatalf("scripts = %+v, want 2", got.Scripts)
	}
	if got.Scripts[0].Inline || !got.Scripts[0].Defer || got.Scripts[0].Async || got.Scripts[0].Type != "module" || got.Scripts[0].URL.String() != "https://a.test/theme/app.js" {
		t.Fatalf("script 0 = %+v", got.Scripts[0])
	}
	if !got.Scripts[1].Inline || got.Scripts[1].URL != nil {
		t.Fatalf("script 1 = %+v", got.Scripts[1])
	}
}

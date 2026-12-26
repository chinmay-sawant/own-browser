package shell

import _ "embed"

// Pages are compiled from ui/*.html. Edit those, then run `go generate`.
//go:generate go run github.com/chinmay-sawant/ownframe/cmd/ownframegen -in ui -out ui_gen.go -pkg shell

//go:embed ui/chrome.css
var browserChromeCSS string

// legacyCenterCSS gives tables inside <center> the alignment old pages expect,
// applies the HTML5 [hidden] UA default, and sets baseline document reset
// rules before the page's styles so authors can override them.
//
//go:embed ui/legacy.css
var legacyCenterCSS string

//
//go:embed ui/strict_replay.css
var strictReplayContentCSS string

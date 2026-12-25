# Third-party notices

Own Browser incorporates third-party Go modules, Unicode character data, and test fixtures. This document lists the direct dependencies, key indirect dependencies, Unicode attribution, font handling notes, and bundled fixture rights for Own Browser as recorded in [go.mod](go.mod).

To reproduce the complete resolved module list from this checkout, run:

```sh
GOWORK=off go list -m all
```

To verify license files directly against your local Go module cache, run:

```sh
GOWORK=off go list -m -f '{{.Path}} {{.Version}} {{.Dir}}' all
```

## Direct dependencies

Licenses below were verified against the module files in the Go module cache and sibling repository checkouts.

| Module | Version | License | Role |
|---|---|---|---|
| `github.com/chinmay-sawant/blinkless` | `v0.2.3` | MIT | HTML/CSS parsing, layout, and WOFF2 decoding |
| `github.com/chinmay-sawant/ownframe` | `v0.0.18` | MIT | Desktop window host, form controls, clipboard, and DevTools dock |
| `github.com/chinmay-sawant/skialess/ebiten` | `v0.2.1` | MIT | Ebiten display-list replay and font policy validation |
| `github.com/hajimehoshi/ebiten/v2` | `v2.10.7` | Apache-2.0 | Cross-platform 2D graphics, windowing, and input |
| `github.com/hajimehoshi/ekuma` | `v0.6.1` | 0BSD | Pure-Go ECMAScript engine for allowlisted embedded pages |
| `github.com/tdewolff/parse/v2` | `v2.8.16` | MIT | CSS and web asset tokenization and parsing |
| `golang.org/x/image` | `v0.49.0` | BSD-3-Clause | Image decoding and SFNT font parsing (`font/sfnt`) |
| `golang.org/x/net` | `v0.65.0` | BSD-3-Clause | HTML5 tokenizer/parser (`html`) and IDNA domain processing (`idna`) |

## Key indirect dependencies

The resolved module graph (`go.mod` indirect requirements and `GOWORK=off go list -m all`) includes the following runtime and rendering support packages:

| Module | Version | License |
|---|---|---|
| `github.com/chinmay-sawant/skialess` | `v0.2.1` | MIT |
| `github.com/tdewolff/canvas` | `v0.0.0-20261118111642-891200a8cf2b` | MIT |
| `github.com/tdewolff/font` | `v0.0.0-20260822205238-d0d2f004b117` | MIT |
| `github.com/tdewolff/minify/v2` | `v2.24.17` | MIT |
| `golang.org/x/text` | `v0.45.0` | BSD-3-Clause |
| `golang.org/x/sync` | `v0.25.0` | BSD-3-Clause |
| `golang.org/x/sys` | `v0.51.0` | BSD-3-Clause |
| `golang.org/x/time` | `v0.14.0` | BSD-3-Clause |
| `github.com/ebitengine/hideconsole` | `v1.0.0` | Apache-2.0 |
| `github.com/ebitengine/oto/v3` | `v3.5.1` | Apache-2.0 |
| `github.com/ebitengine/purego` | `v0.11.3` | Apache-2.0 |
| `github.com/ebitengine/gomobile` | `v0.0.0-20260820040257-d11f821a26a6` | BSD-3-Clause |
| `github.com/andybalholm/brotli` | `v1.3.0` | MIT |
| `github.com/go-text/typesetting` | `v0.3.5` | Unlicense OR BSD-3-Clause |
| `github.com/benoitkugler/textlayout` | `v0.3.2` | MIT |
| `github.com/benoitkugler/textprocessing` | `v0.0.6` | LGPL-2.1 |
| `github.com/srwiley/rasterx` | `v0.0.0-20220730225603-2ab79fcdd4ef` | BSD-3-Clause |
| `github.com/srwiley/scanx` | `v0.0.0-20190309010443-e94503791388` | BSD-3-Clause |
| `github.com/BurntSushi/xgb` | `v0.0.0-20210121224620-deaf085860bc` | BSD-3-Clause |
| `github.com/BurntSushi/xgbutil` | `v0.0.0-20190907113008-ad855c713046` | WTFPL-2.0 |
| `github.com/BurntSushi/graphics-go` | `v0.0.0-20160129215708-b43f31a4a966` | BSD-3-Clause |
| `github.com/golang/freetype` | `v0.0.0-20170609003504-e2365dfdc4a0` | FTL OR GPL-2.0-or-later |
| `github.com/BurntSushi/freetype-go` | `v0.0.0-20160129220410-b763ddbfe298` | FTL OR GPL-2.0-or-later |
| `github.com/jfreymuth/pulse` | `v0.1.3` | MIT |
| `github.com/yuin/goldmark` | `v1.8.5` | MIT |
| `codeberg.org/go-pdf/fpdf` | `v0.12.0` | MIT |
| `github.com/ByteArena/poly2tri-go` | `v0.0.0-20170716161910-d102ad91854f` | BSD-3-Clause |
| `modernc.org/knuth` | `v0.6.0` | BSD-3-Clause |
| `modernc.org/token` | `v1.1.0` | BSD-3-Clause |
| `star-tex.org/x/tex` | `v0.7.1` | BSD-3-Clause |

Note on `github.com/benoitkugler/textprocessing v0.0.6`: this package is licensed under LGPL-2.1 and appears as an indirect dependency in `go.mod`. Verify whether it is linked into the final binary (`GOWORK=off go list -deps ./cmd/own-browser | grep textprocessing`) when preparing binary distributions that require strict LGPL compliance.

## Unicode attribution

`golang.org/x/text` (`v0.45.0`) and `golang.org/x/net/idna` (`v0.65.0`) incorporate data tables derived from the Unicode Character Database and Unicode Technical Standards.

Copyright (c) 1991-2026 Unicode, Inc. All rights reserved. Distributed under the Terms of Use in https://www.unicode.org/copyright.html and the Unicode License v3 (https://www.unicode.org/license.txt).

Permission is hereby granted, free of charge, to any person obtaining a copy of the Unicode data files and any associated documentation (the "Data Files") or Unicode software and any associated documentation (the "Software") to deal in the Data Files or Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, and/or sell copies of the Data Files or Software, and to permit persons to whom the Data Files or Software are furnished to do so, provided that either (a) this copyright and permission notice appear with all copies of the Data Files or Software, or (b) this copyright and permission notice appear in associated Documentation.

## Fonts and system font fallback

Own Browser does not ship proprietary or third-party font files inside this repository.

- **System font fallback**: Text layout and painting fall back to fonts installed on the host operating system through `blinkless`, `skialess`, and `ownframe`.
- **Page-supplied web fonts**: `internal/render/font.go` validates downloaded `@font-face` payloads up to 2 MiB per font using `golang.org/x/image/font/sfnt` and `skialess/ebiten/replay.ValidateUserFont`. Verified WOFF2 fonts are passed in-process as `data:font/woff2;base64,...` URIs; TTF, OTF, and WOFF1 remote fonts fall back to host fonts.
- **Transitive font modules in `go.mod` / module graph**: Upstream rendering dependencies reference `github.com/go-fonts/latin-modern v0.3.3` (GUST Font License 1.0) and `codeberg.org/go-fonts/liberation v0.6.0` (SIL Open Font License 1.1). Retain those license notices if a distribution links those packages.

## Bundled fixtures and test corpora

- **Embedded demo site (`testdata/site/`)**: `index.html`, `chapter.html`, `notes.html`, `d1.html`, `d2.html`, `e.html`, `events.html`, `todo.html`, and `app.js` are original files written for Own Browser and embedded into the binary via `fixture.go`.
- **Compatibility test fixtures (`testdata/wpt/`)**: `testdata/wpt/manifest.json` pins a local offline subset (`wpt-2025-02-01-local-subset`) and app fixtures used only by `go test ./internal/compat`. These files are not embedded into the compiled `own-browser` executable.
- **Minimal React-compatible fixture (`testdata/wpt/fixtures/react-counter.html`)**: Local pinned minimal React-compatible counter fixture (`18.3.1-compat-minimal`), licensed under the MIT License. Used only for automated compatibility testing (`P10.05`, `P10.16`).

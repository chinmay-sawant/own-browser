# Phase 13 · Close the gaps

What the audit of 2026-12-26 found missing or not connected. Numbers in brackets are from the 100-item list. The audit was by searching and reading code, not by testing each feature.

### Phase A: quick wins
- [x] Turn on HTTP/2 [28] (checked against go.dev and Wikipedia)
- [x] Keep `data-*` attributes so site CSS can match them (values over 256 bytes and names the browser acts on are still removed)
- [x] Recover from a panic in page load, layout, asset fetch and SVG decoding
- [ ] Recover from a panic while drawing or handling clicks (needs a change in `ownframe`)
- [x] Read `<meta charset>` for pages that aren't UTF-8

### Phase B: make websites usable
- [x] Send and keep cookies while the browser is open [25]
- [ ] Save cookies to disk so logins survive a restart
- [x] Text fields, dropdowns, checkboxes, radios and GET/POST submit [48-50]
- [ ] File upload and input validation [51, 52]
- [x] Show images and text files; save other files, PDFs included, to `~/Downloads` after asking [29, 30, 45]
- [x] New-tab links, Ctrl/middle click [31, 32] (needs the matching `ownframe` change)
- [x] `mailto:` links show the address to copy; no program is started [35]
- [x] Link clicks in sticky and fixed headers, and on block and flex links (fixed in `ownframe` and `blinkless`)

### Phase C: protections, before any real-site JavaScript
- [x] Enforce CORS, same-origin, cookie flags, CSP, mixed content, permissions [15, 37-40, 44] (CSP3 headers/intersection, `PolicyFetcher`, `Client.NewBrokerRouter`, cookie credentials modes, `form-action`, `base-uri`, default-deny permissions)
- [x] Run each tab in a sandboxed process [41, 42] (Linux seccomp-BPF + Landlock, Windows AppContainer + Job Object, `--renderer` per-tab child process)

### Phase D: JavaScript on real sites

Measured 2026-12-26 by running downloaded scripts offline through `internal/script` (Hacker News, a Wikipedia article, react.dev, a YouTube search):

- As built, no external script loads: requests and module imports are limited to `https://a.test`.
- With that check lifted in a temporary build, every site still stops on missing browser features, among them `self`, `matchMedia`, `Image`, `getElementsByClassName`, `createElementNS`, `createEvent` and some selectors. Fixing these will expose more.
- The Linux sandbox sets resource limits and clears the environment. It does not deny files or network, and no renderer child program uses it. Windows and macOS have no sandbox.

- [x] Enable scripts beyond the built-in pages [2]
- [x] Add a stop button for hung scripts [4]
- [x] Verify on real and React sites: modules, timers, DOM, events, fetch, storage [6-14, 16-20]

### Phase E: everyday browsing
- [ ] Find in page, link address on hover, autofill [54, 56, 61]
- [ ] History page, editable bookmarks, tab restore [65-67]
- [ ] Private window, clear data, settings [68-70]

### Phase F: media and embedded content
- [ ] Canvas, iframes, video, audio [84-87]

### Phase G: speed and upkeep
- [ ] Lazy images and unloading background tabs [92, 94]
- [ ] Crash reports and a Web Platform Tests subset [96, 97]
- [ ] CI across all four repos, including fixing `ownframe` CI after `replace` [99]

Later review: partly done items [1, 3, 21, 22, 26, 27, 36, 60, 83, 91, 93, 95] and unchecked ones [5, 53, 55, 64, 75-78, 80, 81, 88, 89, 100].

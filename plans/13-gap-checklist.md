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
- [ ] Open images, PDFs, text files and downloads safely [29, 30, 45]
- [ ] New-tab links, Ctrl/middle click, `mailto:` [31, 32, 35]
- [ ] Test link clicks in sticky headers and fix if they miss

### Phase C: protections, before any real-site JavaScript
- [ ] Enforce CORS, same-origin, cookie flags, CSP, mixed content, permissions [15, 37-40, 44]
- [ ] Run each tab in a sandboxed process [41, 42]

### Phase D: JavaScript on real sites
- [ ] Enable scripts beyond the built-in pages [2]
- [ ] Add a stop button for hung scripts [4]
- [ ] Verify on real and React sites: modules, timers, DOM, events, fetch, storage [6-14, 16-20]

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

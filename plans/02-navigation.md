# Phase 02 · Follow a link and get back home

[← 01-first-window](01-first-window.md) · [All phases](README.md) · [03-resources →](03-resources.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Verified on Linux amd64 under Xvfb. [Results and screenshots](#observations)
>
> **Estimated effort** 4–8 developer days. Revisit after the viewport composition probe.

## Overview

Start at `/start`. The server redirects to `/book/index.html`. Click **Read chapter two**. The address ends in `/book/next.html`. Press Back and the previous paragraph returns at the same scroll offset. Now repeat while a different request is stuck.

## Executive Summary

**Target** · Open the two pages in [fixture B](fixtures.md#fixture-b) from an address bar. Use injected fixture responses so CI never depends on a live website.

### First change

Start with `internal/navigation` and an in-memory history slice. Write the late-response test before connecting the address bar. Pass the caller’s context to each operation and store the cancellation function with its owner. See [Contexts and structs](https://go.dev/blog/context-and-structs).

### A race you can reproduce

```mermaid
sequenceDiagram
    participant User
    participant Loop as Navigation owner
    participant Loader
    User->>Loop: Open /slow
    Loop->>Loader: Request 41
    User->>Loop: Open /notes/index.html
    Loop->>Loader: Cancel 41, start 42
    Loader-->>Loop: 42 succeeds
    Loop-->>User: Notes appears
    Loader-->>Loop: 41 was already queued
    Loop->>Loop: Drop 41 before touching history
```

Use channels to hold 41 and release it after the first Notes frame. Capture a copy of the title, address, history cursor and painted heading before release. All four must match after release.

### Go practices for navigation ownership

Model the pending request independently of the visible document. The loop alone updates these fields. Workers may receive an ID and a context. They never receive a mutable page or a pointer to the navigation state.

```go
type navigation struct {
	next    uint64
	pending uint64
	cancel  context.CancelFunc
}

func (n *navigation) begin(parent context.Context) (context.Context, uint64) {
	n.stop()
	n.next++
	n.pending = n.next
	ctx, cancel := context.WithCancel(parent)
	n.cancel = cancel
	return ctx, n.pending
}

func (n *navigation) stop() {
	if n.cancel != nil {
		n.cancel()
		n.cancel = nil
	}
	n.pending = 0
}

func (n *navigation) accepts(id uint64) bool {
	return id != 0 && n.pending == id
}
```

Check `accepts` before processing either a success or a failure. Once the document body has been consumed and the new page is ready, clear the pending request. Give the committed document its own lifetime for images and scripts. Cancelling a provisional request must leave the visible document usable.

### Where clicks can go wrong

The [tagged link code](https://github.com/chinmay-sawant/ownframe/blob/v0.0.17/internal/page/nav.go) tests display link rectangles in paint units. It can drop a relative target before calling `OpenLink`. First inspect what the public display exposes for the painted anchor. Map the viewport point into document coordinates exactly once. If a raw target is unavailable, check whether resolving the href when preparing the static page preserves base and fragment behavior. Keep original attributes for future DOM reads.

| Input | Expected outcome | History delta |
|---|---|---|
| HTTP 302 followed by HTML | Final URL and page commit together | +1 |
| Timeout before any commit | Prior page remains usable | 0 |
| Click an existing fragment | Scroll without document fetch | +1 for a new fragment |
| Reload | Replace current entry | 0 |
| Back then follow another page | Drop the former forward path | New page replaces that branch |

## Phase 2: Navigate between static pages

### 2.1 Define trust before requests

- [x] P02.01 Define separate request sources for embedded fixtures, typed network URLs and links in content. A page cannot select the trusted fixture transport by writing a special URL.
- [x] P02.02 Parse absolute HTTP(S) URLs in `internal/navigation`. Reject credentials, control characters, malformed hosts and unsupported schemes before issuing a request.
- [x] P02.03 Put TLS verification and destination policy in `internal/resource`. Verify bad certificates, private destinations and HTTPS downgrades fail. Never disable certificate validation to make a fixture pass.
- [x] P02.04 Check each redirect and the actual connected address against policy. Use an injected resolver and dialer to exercise address changes without touching private services.
- [x] P02.05 Bound redirect count, header size, decompressed document bytes and elapsed time. Test the exact limit and one over for each bound.
- [x] P02.06 Keep remote script tags, event attributes, script URLs, plugins and embedded browsing contexts inert. Verify that a remote page containing the counter from D produces no callbacks.
- [x] P02.07 Disable file picking, external handlers, host IPC and automatic downloads in the content view. A fabricated `data-action` must never invoke a privileged shell action.

### 2.2 Make navigation transactional

- [x] P02.08 Return final response URL, status, repeated headers, MIME type and bounded body from the loader. Test the final URL after a redirect chain. See [OwnFrame limits](versions.md#integration).
- [x] P02.09 Choose document decoding for UTF-8, BOM and supported declared charsets. Test a non-ASCII heading and an unsupported encoding with an explicit error.
- [x] P02.10 Commit HTML on supported responses, including a readable 404 body. Route connection failure and unsupported content types to distinct shell errors.
- [x] P02.11 Resolve links against the final URL and first valid document base. Test sibling, parent, root, fragment, query and scheme-relative references from B.
- [x] P02.12 Assign a monotonic navigation ID to each provisional load. Cancel the previous load on replacement. Delay A until after B commits and prove B keeps its title, URL and pixels.
- [x] P02.13 Store committed URL, title and scroll offset in a browser history entry. A failed provisional load must leave the last committed entry intact.
- [x] P02.14 Make Back and Forward restore the chosen entry. Test A → B → Back → C truncates B and makes Forward unavailable.
- [x] P02.15 Treat fragment changes as same-document navigation. Test scroll to an anchor and confirm the transport's document request count stays constant.
- [x] P02.16 Make Reload replace the current entry and Stop cancel only pending work. Check stack length and pending state after both actions.

### 2.3 Wire the native reader

- [x] P02.17 Prototype separate chrome and content viewports with public OwnFrame APIs. Prove clipping and pointer translation with a page containing a fixed header. If composition is unavailable, document the missing hook before adding controls.
- [x] P02.18 Bind Ctrl+L and Enter to edit and submit the address. Keep the final committed origin visible when content owns focus.
- [x] P02.19 Translate anchor hit tests to raw `href` values before URL resolution. Prove a relative link works despite OwnFrame's absolute-link callback filter.
- [x] P02.20 Wire Back, Forward, Reload and Stop buttons to the same navigation operations as their keyboard shortcuts. Verify button state at both history boundaries.
- [x] P02.21 Exercise wheel scrolling, focus traversal and keyboard activation after resize. Compare the clicked target to the painted anchor bounds.
- [x] P02.22 Run a separate manual `https://example.com/` smoke check with scripting disabled. Record the actual status, final URL and screenshot or mark the network check blocked.

### 2.4 Test navigation while the user keeps typing

- [x] P02.23 Exercise `TestLateFailure` by delivering a timeout for request 41 after 42 succeeds. Assert no stale error banner appears.
- [x] P02.24 Exercise `TestStopBeforeDelivery` with a result already queued. Check that Stop invalidates the ID even if transport cancellation arrives too late.
- [x] P02.25 Change the address field during a pending load. Preserve the edit while exposing the current committed origin separately.
- [x] P02.26 Return a redirect to a denied destination in the fixture transport. Record zero connection attempts to that destination.
- [x] P02.27 Click just outside the content viewport after scrolling. Record zero page activations and one shell action for a toolbar click.

### 2.5 Evidence and exit

Capture a compact event log with request ID, action, committed path, history cursor and scroll offset. Keep credentials and full queries out of the log. Include the first frame after Back and the frame after releasing 41.

- [x] P02.G Run `go test ./internal/navigation ./internal/resource ./internal/shell -count=1 -v`. Attach B's request log, the late-response trace, native Back/Forward frames and both repository results. A live-site outage does not establish a renderer failure.

### Observations

Verified 2026-12-25 in the uncommitted `feature/first-browser-window` worktree based on `2471ac6`. The [native shell](../internal/shell/game.go) gives Ebitengine a separate toolbar and content texture. The [reader](../internal/shell/reader.go) prepares an OwnFrame page before committing navigation. Skialess replays scrolling operations into the texture first, then viewport-fixed operations. Content cannot paint into the top 78 pixels.

| Command | Observed result |
|---|---|
| `GOWORK=off xvfb-run -a go test ./internal/navigation ./internal/resource ./internal/shell -count=1 -v` | **39** top-level tests passed |
| `env -u DISPLAY make test` | **45** top-level tests passed across the repository |
| `make lint` | Formatting and Go vet passed |
| `GOWORK=off xvfb-run -a go test -race -count=1 ./...` | All five test packages passed. The command package compiled |
| `GOWORK=off go mod verify` | All modules verified |

#### Transport and document boundaries · P02.01–11, P02.26

- [URL tests](../internal/navigation/url_test.go) exercise the fixture B reference table, IDNA hosts, rejected credentials and malformed destinations. The toolbar can open the embedded demo. A remote page pointing at the same address remained on the network loader in `TestRemoteDocumentIsInert`.
- [Client tests](../internal/resource/client_test.go) followed a 302 and 307, then preserved two separate Set-Cookie values and decoded a Windows-1252 404 body. Tests covered BOMs, unsupported encodings, MIME types and attachments. [Dial tests](../internal/resource/dial_test.go) checked peer identity, rejected mixed DNS results and failed TLS verification for an untrusted server. A redirect resolving to a private address made zero additional dials.
- The limits are ten redirects, 64 KiB of headers, 8 MiB of decompressed and decoded HTML and 30 seconds for the HTTP operation. Tests exercise the bounds and overflow, including a synthetic clock immediately before, at and after the deadline.
- The [static parser](../internal/shell/document.go) removes scripts, event attributes, picker inputs, plugins and frame elements. A template containing a base tag originally redirected link resolution. Skipping the entire inert subtree corrected it. The shell handles anchor targets without calling document actions. A readable 404 replaces the current display, while connection and MIME failures retain the previous document and show distinct errors.

#### Navigation trace · P02.12–16, P02.23–25

[History tests](../internal/navigation/history_test.go) cover cancellation, reload replacement and branch truncation. [Shell tests](../internal/shell/reader_test.go) exercise the delivered document and paint results. The fixture navigation and delayed response are separate deterministic runs.

| Request | Action | Current path | History position | Scroll in CSS px |
|---|---|---|---|---|
| 1 | Resolve bundled start | `/book/index.html` | 1 of 1 | 0 |
| 2 | Scroll by 48 and click chapter link | `/book/next.html` | 2 of 2 | 0 |
| None | Back | `/book/index.html` | 1 of 2 | **48** |
| None | Forward | `/book/next.html` | 2 of 2 | 0 |
| 3 | Resolve Notes against the first valid base | `/notes/index.html` | 3 of 3 | 0 |
| None | Back twice, scroll down and activate the fragment | `/book/index.html#heading` | 2 of 2 | 40 |
| 42 | Commit Notes while 41 waits | `/notes/index.html` | 1 of 1 | 0 |
| 41 | Release stale result | `/notes/index.html` | 1 of 1 | 0 |

The [offscreen frame after request 41](evidence/02/after-late.png) matched the preceding PNG byte for byte. Reproduce it with `xvfb-run -a go test ./internal/shell -run '^TestLateResponse$' -count=1 -artifacts -outputdir "$scratch"` using an existing scratch directory. A late timeout left the message clear. Stop invalidated an already queued result. A new address draft survived completion while the origin still came from the committed entry.

#### Native checks · P02.17–22, P02.27

The Linux run used Xvfb at 96 DPI with software GL requested. The captures show the actual X11 window. The browser started with a 960 × 640 content area and was resized to 480 × 640.

- [Home](evidence/02/home.png) → [Tab focus after a wheel step](evidence/02/tab.png) → Enter opened chapter two. The painted chapter link also responded to a pointer at window coordinate (80,199).
- [Back](evidence/02/back.png) restored the 48 px offset. [Forward](evidence/02/forward.png) restored chapter two. The [Notes page](evidence/02/notes.png) used the first base URL.
- The [fixed header](evidence/02/fixed.png) stayed below the toolbar. A [click over a covered link](evidence/02/covered.png) left chapter two active. The separate toolbar test scrolls the chapter link behind Reload, confirms only a reload commits and then cancels the next load.
- Ctrl+L and Enter loaded [https://example.com/](evidence/02/example.png) with HTTP **200** at that final URL. Scripts stayed disabled. The first run showed pale text against a light background. The [color regression test](../internal/render/page_test.go) reproduced the incompatible defaults. Setting the reader to light mode made the text legible. A [blocked private destination](evidence/02/blocked.png) kept the public page and its address visible.

This is a static reader for selected test pages. The shell has no process isolation. It does not claim general site compatibility or support for external assets, scripts, arbitrary overlapping CSS hit regions or other desktop hosts.

## Dependencies

[Phase 1](01-first-window.md) provides the literal content view. [Fixture B](fixtures.md#fixture-b) supplies deterministic responses. Public internet access is unnecessary for the race and history checks.

[← 01-first-window](01-first-window.md) · [All phases](README.md) · [03-resources →](03-resources.md)

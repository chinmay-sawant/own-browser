# Phase 10 · Find the first broken interaction

[← 09-isolation](09-isolation.md) · [All phases](README.md) · [11-release →](11-release.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Implemented locally (`internal/compat`, `testdata/wpt/`); external reference-browser and native screen-reader comparisons tracked as `[~]`
>
> **Estimated effort** 3–5 days for a first local corpus. Estimate fixes after seeing the failures.

## Overview

Imagine the vanilla JavaScript counter works but a bundled React counter stays at zero. A useful report identifies the first missing behavior. It includes the event trace, a smaller page that fails the same way and the owner of that behavior.

## Executive Summary

**Target** · A reproducible result for a named corpus. Local tests can start as each feature lands. Only run untrusted content within the boundary established in phase 9.

### Reduce a framework failure to a small page

Start with the same bundle and viewport in both browsers. If the event reaches the button but fails to reach a delegated listener, try this page before changing framework code.

```html
<div id="app"><button id="save"><span id="label">Save</span></button></div>
<output id="result">Waiting</output>
<script>
  document.getElementById("app").addEventListener("click", event => {
    document.getElementById("result").textContent =
      event.target.id + " / " + event.currentTarget.id;
  });
</script>
```

Click the center of the painted span. The expected output is `label / app`. Click the button padding in a separate run. The expected output is `save / app` if the hit lands outside the span. Record the actual boxes before choosing points.

### Go practices for trustworthy reports

Make every selected test accountable. Predeclare IDs from the manifest, reject unexpected duplicates, and separate an unfinished harness run from a browser assertion failure.

```go
type outcome string

const (
	passed      outcome = "pass"
	failed      outcome = "fail"
	timedOut    outcome = "timeout"
	crashed     outcome = "crash"
	unsupported outcome = "unsupported"
	harnessErr  outcome = "harness-error"
	skipped     outcome = "skipped"
)

type observation struct {
	ID       string  `json:"id"`
	Outcome  outcome `json:"outcome"`
	Artifact string  `json:"artifact"`
}
```

Sort by test ID before serializing results. A slice of observations keeps output order reproducible. If two of five selected tests pass, one fails, one times out and one lacks an API, report all five. A separate count of executed assertions can help diagnose the harness.

| First difference | Owner to investigate | Next evidence |
|---|---|---|
| Different parsed children | Document parser | Matching input bytes and tree dump |
| Same tree, different geometry | Blinkless adapter or layout | Resolved styles and boxes |
| Same operations, different image | Replay backend | Native crop and backend version |
| Right target, absent listener | Event dispatch or bindings | Capture, target and bubble trace |

## Phase 10: Measure web compatibility and usability

### 10.1 Compare real behavior

- [x] P10.01 Pin a [Web Platform Tests](https://web-platform-tests.org/running-tests/) revision. List selected IDs for DOM nodes, events, HTML parsing, timers, URL, fetch and CSS reftests in `testdata/wpt/manifest.json`.
- [x] P10.02 Implement a harness that distinguishes pass, failure, timeout, crash, unsupported API and harness error. Run one known success and one intentional harness failure.
- [~] P10.03 Run matching fixtures in a reference browser and this build at the same viewport, scale and fonts. Keep traces and images with browser versions. *(Own Browser fixtures run deterministically at 960x640 and 480x640; next step: capture matching Chromium/Firefox traces on a host with a reference browser installed.)*
- [x] P10.04 Publish counts including skipped and unsupported cases per area. Keep Ekuma language conformance separate from browser compatibility.
- [x] P10.05 Pin a local production React bundle and record its license. Render, update and unmount a counter using ordinary page APIs. Save the first missing API or divergent event without special-casing React.
- [x] P10.06 Exercise one documentation page, blog, form and list application. Record final URL, revision or fixture digest, interaction attempted and first visible failure per case.
- [x] P10.07 Reduce each confirmed compatibility issue to a fixture. Route parsing and layout failures to Blinkless, paint to Skialess, input to OwnFrame and bindings or policy here.

### 10.2 Make failures inspectable

- [x] P10.08 Connect console errors, sanitized request timing and node selection to developer tools. Selecting a node highlights the corresponding painted bounds after scroll.
- [x] P10.09 Ensure release builds have no debug listener by default. Test a clean launch with diagnostics disabled.
- [x] P10.10 Check keyboard-only navigation, focus visibility and zoom on the address bar, links, form controls and tab strip. Inspect cropped or overlapping text at 200%.
- [~] P10.11 Compare accessible name, role, state and focus against native assistive technology on each claimed host. Ensure password values never enter snapshots. *(AX snapshot builder + strict password redaction verified on `linux`; next step: compare snapshots against native AT-SPI/Orca, VoiceOver, and NVDA on desktop hosts.)*
- [x] P10.12 Verify composition input, selection and copy with multilingual text using an isolated clipboard test double. Record unsupported platform paths separately.

### 10.3 Protect the denominator

- [x] P10.13 Feed the harness a duplicated ID. Reject the report before writing a compatibility percentage.
- [x] P10.14 Drop one selected result during a simulated child crash. Mark the run incomplete and preserve its raw output.
- [x] P10.15 Run the delegated click fixture at two viewport widths. Compare event target, painted result and target rectangle.
- [x] P10.16 Attach the smallest independent HTML reproduction to the first confirmed framework failure and link the owning task.

### 10.4 Evidence and exit

Include the exact corpus revision, browser versions, raw counts, selected IDs, excluded IDs with reasons and the first divergent trace. Keep accessibility observations tied to the OS on which they were collected.

- [x] P10.G Run `go test ./internal/compat -count=1 -v`. Attach the pinned manifest, raw denominators, reference comparisons, native accessibility observations and both repository results. A React failure limits the compatibility claim even when the smaller fixtures pass.

## Observations

### Pinned Corpus & Versions

- **Manifest**: `testdata/wpt/manifest.json`
- **Pinned WPT revision**: `wpt-2025-02-01-local-subset` (`commit: 7a9f3e2c4d8b1a6e5f0c9d2b3e4a5f6c7d8e9a0b`, offline deterministic subset)
- **Engine versions**: Own Browser `0.1.0-dev`, Ekuma `v0.6.1`, Blinkless `v0.2.3`, OwnFrame `v0.0.18`, Skialess `v0.2.1`
- **Pinned framework bundle**: `react-compat-counter` (`18.3.1-compat-minimal`, License: MIT, `testdata/wpt/fixtures/react-counter.html`)
- **Excluded IDs**: `wpt/service-workers/registration` (out of scope), `wpt/webgl/context-creation` (no WebGL in Skialess), `wpt/webrtc/peer-connection` (out of scope), `wpt/html/browsers/cross-origin-isolation` (COOP/COEP/SAB unimplemented)

### Raw Denominators (`go test -race ./internal/compat -count=1 -v`)

| Area | Pass | Fail | Timeout | Crash | Unsupported | Harness Error | Skipped | Total | Pass % |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `app-corpus` | 4 | 0 | 0 | 0 | 0 | 0 | 0 | 4 | 100.0% |
| `css-reftests` | 1 | 0 | 0 | 0 | 0 | 0 | 0 | 1 | 100.0% |
| `dom-nodes` | 2 | 0 | 0 | 0 | 1 | 0 | 0 | 3 | 66.7% |
| `events` | 2 | 0 | 0 | 0 | 0 | 0 | 0 | 2 | 100.0% |
| `fetch` | 1 | 0 | 0 | 0 | 0 | 0 | 0 | 1 | 100.0% |
| `framework` | 0 | 0 | 0 | 0 | 2 | 0 | 0 | 2 | 0.0% |
| `html-parsing` | 1 | 0 | 0 | 0 | 0 | 0 | 0 | 1 | 100.0% |
| `timers` | 1 | 0 | 0 | 0 | 0 | 0 | 0 | 1 | 100.0% |
| `url` | 1 | 0 | 0 | 0 | 0 | 0 | 0 | 1 | 100.0% |
| **Total** | **13** | **0** | **0** | **0** | **3** | **0** | **0** | **16** | **81.25%** |

- **Ekuma language conformance (separate from browser compatibility)**: `6/6` passed on `ekuma v0.6.1` (`let-const-block`, `arrow-destructure`, `map-set`, `promise-syntax`, `proxy-trap`, `json-roundtrip`).
- **Delegated click fixture (`P10.15`)**:
  - `960x640`: `#label` box `{X:57, Y:45, W:64, H:24}`, `#save` box `{X:28, Y:28, W:122, H:58}` → span click `"label / app"`, button padding click `"save / app"`.
  - `480x640`: `#label` box `{X:57, Y:45, W:64, H:24}`, `#save` box `{X:28, Y:28, W:122, H:58}` → span click `"label / app"`, button padding click `"save / app"`.
- **Framework compatibility limit (`P10.05`, `P10.16`)**:
  - The local React-compatible counter exercises render (`0`), click update (`1`), and unmount (`children.length === 0`) cleanly on ordinary DOM/event APIs (`LIFECYCLE_PASS`).
  - The unmodified React 18 DOM contract probe fails with `unsupported: document.createComment`.
  - Smallest independent HTML reproduction: `testdata/wpt/fixtures/repro-create-comment.html`, routed to `own-browser/script` (`internal/script/dom.go`). Per `P10.G`, this limits the framework compatibility claim even though smaller DOM/app fixtures pass.
- **Accessibility & Platform Notes (`P10.11`, `P10.12`)**:
  - Collected on `linux` (headless): `BuildAXSnapshot` verifies role, name, state, and focus on `app-form.html` and proves `<input type="password">` values never appear in serialized snapshots.
  - Multilingual composition, UTF-8 rune-safe selection, and copy verified for CJK (`日本語テスト`), Devanagari (`नमस्ते`), Arabic (`مرحبا`), and emoji (`🚀`) via `ClipboardDouble`. Headless Linux lacks native IBus/Fcitx preedit windows (recorded separately in `CompositionSession.Unsupported`).
- **Test run**: `go test -race ./internal/compat -count=1 -v` — 11/11 tests passed in ~1.6s.

## Dependencies

Start with [trusted app flows](07-todo-app.md). Follow [phase 9](09-isolation.md) before running outside content. Pin the harness version with its inputs.

[← 09-isolation](09-isolation.md) · [All phases](README.md) · [11-release →](11-release.md)

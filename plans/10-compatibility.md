# Phase 10 · Find the first broken interaction

[← 09-isolation](09-isolation.md) · [All phases](README.md) · [11-release →](11-release.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Open, no implementation evidence yet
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

- [ ] P10.01 Pin a [Web Platform Tests](https://web-platform-tests.org/running-tests/) revision. List selected IDs for DOM nodes, events, HTML parsing, timers, URL, fetch and CSS reftests in `testdata/wpt/manifest.json`.
- [ ] P10.02 Implement a harness that distinguishes pass, failure, timeout, crash, unsupported API and harness error. Run one known success and one intentional harness failure.
- [ ] P10.03 Run matching fixtures in a reference browser and this build at the same viewport, scale and fonts. Keep traces and images with browser versions.
- [ ] P10.04 Publish counts including skipped and unsupported cases per area. Keep Ekuma language conformance separate from browser compatibility.
- [ ] P10.05 Pin a local production React bundle and record its license. Render, update and unmount a counter using ordinary page APIs. Save the first missing API or divergent event without special-casing React.
- [ ] P10.06 Exercise one documentation page, blog, form and list application. Record final URL, revision or fixture digest, interaction attempted and first visible failure per case.
- [ ] P10.07 Reduce each confirmed compatibility issue to a fixture. Route parsing and layout failures to Blinkless, paint to Skialess, input to OwnFrame and bindings or policy here.

### 10.2 Make failures inspectable

- [ ] P10.08 Connect console errors, sanitized request timing and node selection to developer tools. Selecting a node highlights the corresponding painted bounds after scroll.
- [ ] P10.09 Ensure release builds have no debug listener by default. Test a clean launch with diagnostics disabled.
- [ ] P10.10 Check keyboard-only navigation, focus visibility and zoom on the address bar, links, form controls and tab strip. Inspect cropped or overlapping text at 200%.
- [ ] P10.11 Compare accessible name, role, state and focus against native assistive technology on each claimed host. Ensure password values never enter snapshots.
- [ ] P10.12 Verify composition input, selection and copy with multilingual text using an isolated clipboard test double. Record unsupported platform paths separately.

### 10.3 Protect the denominator

- [ ] P10.13 Feed the harness a duplicated ID. Reject the report before writing a compatibility percentage.
- [ ] P10.14 Drop one selected result during a simulated child crash. Mark the run incomplete and preserve its raw output.
- [ ] P10.15 Run the delegated click fixture at two viewport widths. Compare event target, painted result and target rectangle.
- [ ] P10.16 Attach the smallest independent HTML reproduction to the first confirmed framework failure and link the owning task.

### 10.4 Evidence and exit

Include the exact corpus revision, browser versions, raw counts, selected IDs, excluded IDs with reasons and the first divergent trace. Keep accessibility observations tied to the OS on which they were collected.

- [ ] P10.G Run `go test ./internal/compat -count=1 -v`. Attach the pinned manifest, raw denominators, reference comparisons, native accessibility observations and both repository results. A React failure limits the compatibility claim even when the smaller fixtures pass.

## Dependencies

Start with [trusted app flows](07-todo-app.md). Follow [phase 9](09-isolation.md) before running outside content. Pin the harness version with its inputs.

[← 09-isolation](09-isolation.md) · [All phases](README.md) · [11-release →](11-release.md)

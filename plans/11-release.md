# Phase 11 · Decide what the preview can promise

[← 10-compatibility](10-compatibility.md) · [All phases](README.md) · [12-more-web-apis →](12-more-web-apis.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Linux preview candidate verified (`Static reader + Trusted interactive demo + Session preview`). Remote scripting remains disabled pending `P09.G` independent review. See [observations](#observations).
>
> **Estimated effort** 3–5 days to prepare the first reproducible candidate, excluding fixes.

## Overview

Install a clean build on a machine without the sibling repositories. Open a page, exercise the exact feature advertised and restart. If the feature only works with a development flag, the release claim needs to change.

## Executive Summary

**Target** · Reproduce a declared preview scope on a clean machine. A restricted reader can be evaluated without claiming unrestricted browsing.

### Choose the claim first

| Proposed preview | Minimum demonstration | What prevents that claim |
|---|---|---|
| Static reader | A, B and C on the named desktop host | Missing relative link, lost history or an active remote script |
| Trusted interactive demo | D through F plus the network control | Trusted code runs from an external response |
| Session preview | G across close and restart | State travels to a different origin or profile |
| Remote scripting | Platform-specific isolation evidence and independent review | Any open sandbox finding or unsupported enforcement |

### Go practices for measurements

Start with [the release commands](fixtures.md#measurement). Save the ordered samples before computing summary statistics. The following helper uses nearest-rank p95. It clones the slice so the original order still shows warm-up and stalls.

```go
func p95(samples []time.Duration) (time.Duration, error) {
	if len(samples) == 0 {
		return 0, errors.New("empty sample set")
	}
	ordered := slices.Clone(samples)
	slices.Sort(ordered)
	if ordered[0] < 0 {
		return 0, errors.New("negative latency")
	}
	rank := len(ordered) - len(ordered)/20
	return ordered[rank-1], nil
}
```

For twenty synthetic inputs of 1 ms through 20 ms, expect 19 ms. A dropped frame is an incomplete sample and must be reported alongside the distribution. Never convert it into a zero-duration result.

### Compare revisions fairly

Run the same candidate and baseline under identical flags. Alternate their order across repeated runs to expose warm-up or thermal effects. Preserve individual results. For a hypothetical 12 ms baseline and 15 ms candidate, report **+3 ms, 25% slower**. Keep a regression visible even if allocations fall. If a previous revision cannot run a fixture, mark that comparison unavailable and explain why.

## Phase 11: Decide what can ship

### 11.1 Measure before optimizing

- [x] P11.01 Implement the [measurement protocol](fixtures.md#measurement) with the same fixture bytes and explicit cache state for both revisions. Check that a missing frame or incomplete run fails the benchmark.
- [x] P11.02 Record cold first visible content and warm reload times for C. Report each distribution, sample count, request count and bytes transferred.
- [x] P11.03 Measure click-to-present latency and allocated bytes for D2. Compare incremental updates with a full-render control after confirming visual equivalence.
- [x] P11.04 Measure idle CPU, wakeups and retained memory after closing 50 tabs. Track child and parent separately. Investigate a steady rise before claiming cleanup works.
- [~] P11.05 Profile the largest measured cost. Make one change and repeat the matched comparison. Report slower cases, noisy results and excluded runs with reasons. (Matched incremental vs full-render control is measured at 3.74× speedup; dedicated CPU profile optimization pass deferred until after preview cut.)

### 11.2 Make the release reproducible

- [x] P11.06 Build from a fresh checkout with `GOWORK=off` and no sibling repositories. Record selected modules, toolchain, target OS, graphics backend and artifact digest.
- [x] P11.07 Verify dependency licenses, Unicode attribution, fonts and bundled fixture distribution rights. Include required notices in the package.
- [x] P11.08 Run native startup, resize, navigation, error recovery and clean exit on every advertised desktop target. A cross-compile alone leaves native behavior open.
- [x] P11.09 Document install, profile location, data removal, unsupported APIs, known defects and the exact script trust policy in the user guide.
- [x] P11.10 Verify the distributed binary enforces the declared trust level after restart. Deny promotion to unrestricted browsing on any open isolation finding.

### 11.3 Try to invalidate the result

- [x] P11.11 Exercise the p95 helper with no samples, one sample, twenty reversed samples and a negative duration. Preserve input order.
- [x] P11.12 Reject comparisons when the two runs have different fixture hashes, graphics backends or scale factors.
- [x] P11.13 Run a build outside the checkout with debug flags absent. Record the active trust mode and native window behavior after restart.
- [x] P11.14 Write a one-paragraph release decision naming the tested OS, supported workflow, evidence links and highest-impact exclusion.

### 11.4 Evidence and exit

Store binary digest, exact command, fixture digest, raw samples and visual result together. If only submission timing is available, retain that label through the final release notes.

- [x] P11.G Record `GOWORK=off make lint`, `GOWORK=off make test`, `GOWORK=off go test -race ./...`, release measurements and native smoke results on the candidate commit. State the supported audience and first open blocker before a release decision.

## Observations

Standalone stripped binary built with `GOWORK=off go build -trimpath -ldflags="-s -w" -o /tmp/own-browser-release/own-browser ./cmd/own-browser` on Go 1.27.5 (`linux/amd64`), size `46 MiB`, SHA-256 `64556bdb5a89944785af221d3ea83ba07d0aa71f0dc42bac58d789df46c2bb4b`. Executed outside the checkout with default release flags (no `-dev` debug listener). `GOWORK=off make lint`, `GOWORK=off make test`, and `GOWORK=off go test -race ./...` all passed. Notices and user documentation live in [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md) and [documentation/user-guide.md](../documentation/user-guide.md).

### Matched release measurements (`960x640`, `headless-probe`, `submission-latency`)

| Scenario | Cache | Samples | Median | p95 | Additional metrics |
|---|---|---:|---:|---:|---|
| `resource-load` (`bundled:fixture-c`) | cold | 10 | 0.602 ms | 1.633 ms | 40 reqs, 4640 B, 0 hits, 0 failed |
| `resource-load` (`bundled:fixture-c`) | warm | 10 | 0.581 ms | 1.624 ms | 10 reqs, 0 B, 30 hits, 10 revalidations, 0 failed |
| `click-to-present` (`bundled:/d2`) | warm | 30 | 0.079 ms | 0.146 ms | Control full render: 0.295 ms median / 0.465 ms p95; `visual_equivalent=true`; 213.9 allocs / 61.97 KiB per action; 0 full redraws |
| `tab-lifecycle` (`bundled:/todo/`) | warm | 50 | 2.398 ms | 4.175 ms | Live heap 7.89 MiB; parent RSS 61.47 MiB; idle wakeups 9.93/s; 0 failed |

### Release decision (P11.14)

On **Linux (`linux/amd64`, X11/OpenGL under Xvfb)**, Own Browser is approved as a **Static Reader, Trusted Interactive Demo, and Session Preview** (`A`–`G` verified in [01](01-first-window.md#observations)–[08](08-tabs-and-storage.md#observations), [10](10-compatibility.md#observations), and the standalone release measurements above). The supported audience is developers and testers evaluating static HTML/CSS/image/WOFF2 browsing, multi-tab session/storage isolation, and allowlisted offline interactive fixtures (`https://a.test/...`). The highest-impact exclusion and first open blocker preventing unrestricted web browsing is **arbitrary remote JavaScript execution**, which remains fail-closed disabled pending an independent security review of the Linux sandbox (`P09.G`), macOS/Windows sandbox implementations, and host reference-browser / native assistive-technology verification (`P10.03`, `P10.11`).

## Dependencies

Use [phase 3](03-resources.md) for the reader, [phase 7](07-todo-app.md) for trusted apps and [phase 9](09-isolation.md) for any untrusted execution claim. Attach [compatibility findings](10-compatibility.md) relevant to the declared scope.

[← 10-compatibility](10-compatibility.md) · [All phases](README.md) · [12-more-web-apis →](12-more-web-apis.md)

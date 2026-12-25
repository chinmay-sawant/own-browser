# Phase 11 · Decide what the preview can promise

[← 10-compatibility](10-compatibility.md) · [All phases](README.md) · [12-more-web-apis →](12-more-web-apis.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Open, no implementation evidence yet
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

- [ ] P11.01 Implement the [measurement protocol](fixtures.md#measurement) with the same fixture bytes and explicit cache state for both revisions. Check that a missing frame or incomplete run fails the benchmark.
- [ ] P11.02 Record cold first visible content and warm reload times for C. Report each distribution, sample count, request count and bytes transferred.
- [ ] P11.03 Measure click-to-present latency and allocated bytes for D2. Compare incremental updates with a full-render control after confirming visual equivalence.
- [ ] P11.04 Measure idle CPU, wakeups and retained memory after closing 50 tabs. Track child and parent separately. Investigate a steady rise before claiming cleanup works.
- [ ] P11.05 Profile the largest measured cost. Make one change and repeat the matched comparison. Report slower cases, noisy results and excluded runs with reasons.

### 11.2 Make the release reproducible

- [ ] P11.06 Build from a fresh checkout with `GOWORK=off` and no sibling repositories. Record selected modules, toolchain, target OS, graphics backend and artifact digest.
- [ ] P11.07 Verify dependency licenses, Unicode attribution, fonts and bundled fixture distribution rights. Include required notices in the package.
- [ ] P11.08 Run native startup, resize, navigation, error recovery and clean exit on every advertised desktop target. A cross-compile alone leaves native behavior open.
- [ ] P11.09 Document install, profile location, data removal, unsupported APIs, known defects and the exact script trust policy in the user guide.
- [ ] P11.10 Verify the distributed binary enforces the declared trust level after restart. Deny promotion to unrestricted browsing on any open isolation finding.

### 11.3 Try to invalidate the result

- [ ] P11.11 Exercise the p95 helper with no samples, one sample, twenty reversed samples and a negative duration. Preserve input order.
- [ ] P11.12 Reject comparisons when the two runs have different fixture hashes, graphics backends or scale factors.
- [ ] P11.13 Run a build outside the checkout with debug flags absent. Record the active trust mode and native window behavior after restart.
- [ ] P11.14 Write a one-paragraph release decision naming the tested OS, supported workflow, evidence links and highest-impact exclusion.

### 11.4 Evidence and exit

Store binary digest, exact command, fixture digest, raw samples and visual result together. If only submission timing is available, retain that label through the final release notes.

- [ ] P11.G Record `GOWORK=off make lint`, `GOWORK=off make test`, `GOWORK=off go test -race ./...`, release measurements and native smoke results on the candidate commit. State the supported audience and first open blocker before a release decision.

## Dependencies

Use [phase 3](03-resources.md) for the reader, [phase 7](07-todo-app.md) for trusted apps and [phase 9](09-isolation.md) for any untrusted execution claim. Attach [compatibility findings](10-compatibility.md) relevant to the declared scope.

[← 10-compatibility](10-compatibility.md) · [All phases](README.md) · [12-more-web-apis →](12-more-web-apis.md)

# Phase 03 · Watch late assets settle into place

[← 02-navigation](02-navigation.md) · [All phases](README.md) · [04-ekuma →](04-ekuma.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Open, no implementation evidence yet
>
> **Estimated effort** 4–8 developer days before any upstream font work.

## Overview

Two stylesheets disagree about the label color. The second arrives first. Two green tiles share an image that takes longer than either stylesheet. The page should finish blue, with both green tiles and a link that still responds where you see it.

## Executive Summary

**Target** · Reproduce [fixture C](fixtures.md#fixture-c), including reversed arrival order. Start with the resources that affect the first visible frame.

### First change

Put the limiter and response handling in `internal/resource`. Exercise the [HTTP client](https://pkg.go.dev/net/http#Client) through an injected transport, then add the two stylesheet slots. Keep network workers independent of page methods. Use [cancellation-aware sends](https://go.dev/blog/pipelines) so a worker can exit when the consumer leaves.

### Run the same page three ways

| Run | Release order | Expected observation |
|---|---|---|
| Normal | First CSS, second CSS, image | Blue label, both green samples, one image transfer |
| Reversed | Second CSS, image, first CSS | Same final pixels. The last arrival cannot turn the label red |
| Abandoned | Second CSS, navigate to Notes, then release the rest | Notes unchanged. No old image invalidates the new document |

Allocate a slot when discovering each stylesheet. Store its source position, base URL and completion state. Rebuild the ordered stylesheet inputs from these slots. Never append rules to a global list in download order. For an import, put the imported rules at their import site. Test a failed slot between two working sheets.

### Go practices for bounded reads

Use one configured transport for a given network policy. The code that gets a successful HTTP response owns closing its body, even if a decoder rejects the type. Keep the byte limiter independently testable using `strings.NewReader`.

```go
var errAssetTooLarge = errors.New("asset exceeds byte budget")

func readAsset(r io.Reader, limit int64) ([]byte, error) {
	if limit < 0 || limit == math.MaxInt64 {
		return nil, fmt.Errorf("invalid byte limit %d", limit)
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read asset: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, errAssetTooLarge
	}
	return data, nil
}
```

Use a small, validated policy limit. The extra byte distinguishes an exact fit from truncation. Count after decompression. A request limit alone cannot stop many small responses from exhausting a per-document budget. Reserve bytes before admitting work, return unused capacity on every exit and gate pixel allocations independently.

### Trace a shifted link

Take one snapshot after layout reserves the two 32 × 32 boxes. Save the Notes link rectangle by value. Release the PNG, redraw and compare the new rectangle to the saved one. In the second variant, remove explicit dimensions and release a tall image. A click at the new center must navigate. A click at the old center must do nothing when it no longer overlaps.

## Phase 3: Load stylesheets, images and fonts

### 3.1 Discover and schedule resources

- [ ] P03.01 Discover stylesheet links, inline styles, images and script metadata using HTML tokens. A commented tag and markup inside raw script text must create zero requests.
- [ ] P03.02 Resolve CSS `url()` and `@import` relative to each stylesheet's final URL. Limit import depth and reject cyclic imports with a useful diagnostic.
- [ ] P03.03 Key requests by URL, resource kind, document policy and credentials mode. Coalesce compatible duplicates within a navigation.
- [ ] P03.04 Add bounded concurrency and aggregate document budgets. Show a slow image cannot starve stylesheet loading.
- [ ] P03.05 Deliver each completion to the owning loop. Reject a stale generation after cancellation even when a worker already queued its result.
- [ ] P03.06 Apply resource-specific type checks before decode. Preserve readable content when an image returns HTML or a stylesheet returns 404.

### 3.2 Paint deterministic results

- [ ] P03.07 Merge styles in document order regardless of completion order. Capture the final computed color and painted color in C.
- [ ] P03.08 Decode a bounded local PNG after checking dimensions and total pixel budget. Give the renderer the verified image through `Page.SetImage` or a proven public equivalent.
- [ ] P03.09 Reserve declared image dimensions before completion. Confirm the following paragraph stays put when the image arrives.
- [ ] P03.10 Relayout an image with unknown intrinsic dimensions. Compare link bounds before and after arrival and click the new location.
- [ ] P03.11 Probe the public font loading path with a licensed bundled face. Compare text metrics before and after swapping faces. Record any missing public font registration API as a blocker.
- [ ] P03.12 Keep fallback text readable when font parsing fails. Cap downloaded font bytes and record the rejected resource once.
- [ ] P03.13 Batch completions into a single scheduled redraw per frame. Compare the final display to a fresh render with all resources present.

### 3.3 Make cancellation and budgeting observable

- [ ] P03.14 Add a table test with limit 4 and bodies of 0, 4 and 5 bytes. Require `errors.Is(err, errAssetTooLarge)` only for 5.
- [ ] P03.15 Use a reader that returns both partial bytes and an error. Keep the partial image out of the cache.
- [ ] P03.16 Cancel a duplicate image consumer while its sibling still waits. Prove the remaining consumer receives the image exactly once.
- [ ] P03.17 Cancel the final consumer. Verify the transport closes, pending work drains and its byte reservation returns to zero.
- [ ] P03.18 Keep the same relative image name on two different base URLs. Confirm the second receives its own bytes and distinct painted color.

### 3.4 Evidence and exit

Attach the discovery and arrival indices for each stylesheet, request counts by final URL, link rectangles and samples from the two tiles. If the final display is right but the window stays red, inspect invalidation and replay before changing the cascade.

- [ ] P03.G Run `go test -race ./internal/resource ./internal/render -count=1 -v`. Attach request order, final color, image samples and two viewport captures with both repository results. This is the first static reader milestone.

## Dependencies

Use the [navigation owner](02-navigation.md) for final URLs and lifetime. Start with the in-memory transport and [resource fixture](fixtures.md#fixture-c).

[← 02-navigation](02-navigation.md) · [All phases](README.md) · [04-ekuma →](04-ekuma.md)

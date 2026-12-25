# Phase 03 · Watch late assets settle into place

[← 02-navigation](02-navigation.md) · [All phases](README.md) · [04-ekuma →](04-ekuma.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Verified on Linux amd64 under Xvfb. [Results and captures](#observations)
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

- [x] P03.01 Discover stylesheet links, inline styles, images and script metadata using HTML tokens. A commented tag and markup inside raw script text must create zero requests. (`internal/resource/discover.go`, `TestDiscoverHTMLFixtureC`, `TestDiscoverHTMLIgnoresCommentsRawTextAndTemplate`)
- [x] P03.02 Resolve CSS `url()` and `@import` relative to each stylesheet's final URL. Limit import depth and reject cyclic imports with a useful diagnostic. (`internal/resource/css.go`, `TestParseCSSImportAndURLResolution`, `TestStylesheetSlotsCycleAndDepth`, `TestFixtureCImportRedirectAndFont`)
- [x] P03.03 Key requests by URL, resource kind, document policy and credentials mode. Coalesce compatible duplicates within a navigation. (`internal/resource/scheduler.go`, `TestSchedulerCoalescing`, `TestFixtureCNormalAndReversed`)
- [x] P03.04 Add bounded concurrency and aggregate document budgets. Show a slow image cannot starve stylesheet loading. (`internal/resource/scheduler.go`, `TestSchedulerSlowImageCannotStarveStylesheet`, `TestSchedulerBudgetExceeded`)
- [x] P03.05 Deliver each completion to the owning loop. Reject a stale generation after cancellation even when a worker already queued its result. (`internal/resource/scheduler.go`, `internal/shell/assets.go`, `TestFixtureCAbandoned`)
- [x] P03.06 Apply resource-specific type checks before decode. Preserve readable content when an image returns HTML or a stylesheet returns 404. (`internal/resource/asset.go`, `TestFetchAssetPolicyAndBodyClose`, `TestFixtureCImportRedirectAndFont`)

### 3.2 Paint deterministic results

- [x] P03.07 Merge styles in document order regardless of completion order. Capture the final computed color and painted color in C. (`internal/resource/scheduler.go`, `internal/render/assets_test.go`, `internal/shell/assets_test.go`, `TestFixtureCNormalAndReversed`)
- [x] P03.08 Decode a bounded local PNG after checking dimensions and total pixel budget. Give the renderer the verified image through `Page.SetImage` or a proven public equivalent. (`internal/render/assets.go`, `TestVerifyImage`, `TestFixtureCReservedAndOrdered`)
- [x] P03.09 Reserve declared image dimensions before completion. Confirm the following paragraph stays put when the image arrives. (`TestFixtureCReservedAndOrdered`, `TestFixtureCNormalAndReversed`)
- [x] P03.10 Relayout an image with unknown intrinsic dimensions. Compare link bounds before and after arrival and click the new location. (`TestFixtureCTallImageRelayout`, `TestFixtureCTallImageClickShift`)
- [x] P03.11 Probe the public font loading path with a licensed bundled face. Compare text metrics before and after swapping faces. Record any missing public font registration API as a blocker. (`internal/render/font.go`, `TestFontPublicPathProbe`; WOFF2 `data:` URI verified with BSD `GoMonoProbe` subset; missing `ownframe.Page.SetFont` for non-WOFF2 recorded below)
- [x] P03.12 Keep fallback text readable when font parsing fails. Cap downloaded font bytes and record the rejected resource once. (`internal/render/font.go`, `TestVerifyFont`, `TestFontFallbackOnFailure`, `TestFixtureCImportRedirectAndFont`)
- [x] P03.13 Batch completions into a single scheduled redraw per frame. Compare the final display to a fresh render with all resources present. (`internal/shell/assets.go`, `TestFixtureCReservedAndOrdered`, `TestFixtureCNormalAndReversed`)

### 3.3 Make cancellation and budgeting observable

- [x] P03.14 Add a table test with limit 4 and bodies of 0, 4 and 5 bytes. Require `errors.Is(err, errAssetTooLarge)` only for 5. (`TestReadAssetBoundary`)
- [x] P03.15 Use a reader that returns both partial bytes and an error. Keep the partial image out of the cache. (`TestReadAssetRejectsPartialError`, `TestSchedulerPartialReadNotCached`)
- [x] P03.16 Cancel a duplicate image consumer while its sibling still waits. Prove the remaining consumer receives the image exactly once. (`TestSchedulerCancelDuplicateConsumer`)
- [x] P03.17 Cancel the final consumer. Verify the transport closes, pending work drains and its byte reservation returns to zero. (`TestSchedulerCancelFinalConsumerDrainsAndReleasesBudget`)
- [x] P03.18 Keep the same relative image name on two different base URLs. Confirm the second receives its own bytes and distinct painted color. (`TestSchedulerDistinctBaseURLsSameRelativeName`, `TestSameRelativeImageDifferentBases`)

### 3.4 Evidence and exit

Attach the discovery and arrival indices for each stylesheet, request counts by final URL, link rectangles and samples from the two tiles. If the final display is right but the window stays red, inspect invalidation and replay before changing the cascade.

- [x] P03.G Run `go test -race ./internal/resource ./internal/render -count=1 -v`. Attach request order, final color, image samples and two viewport captures with both repository results. This is the first static reader milestone.

### Observations

Verified on 2026-12-25 on Linux amd64 under Xvfb.

| Command | Observed result |
|---|---|
| `make lint` | `gofmt` clean, `go vet ./...` passed |
| `make test` | All packages and milestone checks passed |
| `GOWORK=off go test -race ./internal/resource ./internal/render -count=1 -v` | `internal/resource` PASS (3.12s), `internal/render` PASS (1.57s) |
| `GOWORK=off go test -race -count=1 ./...` | All packages passed (`root`, `navigation`, `render`, `resource`, `shell`) |

#### Fixture C traces · P03.01–10, P03.13, P03.18

- **Normal run** (`internal/shell/assets_test.go`, `TestFixtureCNormalAndReversed`):
  - Discovery slots: `0:/assets/first.css`, `1:/assets/second.css`
  - Arrival order: `first.css:0`, `second.css:1`, `tile.png:2`
  - Requests by final URL: `/assets/index.html=1`, `/assets/first.css=1`, `/assets/second.css=1`, `/assets/tile.png=1` (two `<img>` tags coalesced into one transfer)
  - `#label` painted color: `#175cd3` (blue)
  - `#below` Notes link rectangle: `(8,102)-(50,119)` before PNG arrival, `(8,102)-(50,119)` after PNG arrival (no shift)
  - Tile samples: `tile0=(8,50)-(40,82)` `#16803c`, `tile1=(40,50)-(72,82)` `#16803c`
- **Reversed run** (`TestFixtureCNormalAndReversed`):
  - Arrival order: `second.css:0`, `tile.png:1`, `first.css:2`
  - Requests by final URL: `/assets/index.html=1`, `/assets/first.css=1`, `/assets/second.css=1`, `/assets/tile.png=1`
  - `#label` painted color: `#175cd3` (blue; late `first.css` cannot turn the label red)
  - Final PNG (`6878` bytes) is byte-for-byte identical to the normal run and to a fresh all-present render.
- **Abandoned run** (`TestFixtureCAbandoned`):
  - Committed `/notes/index.html` (`gen=2`) after `second.css` (`gen=1`), then released `first.css` and `tile.png` from `gen=1`. Notes PNG (`6162` bytes) stayed byte-identical and old completions were rejected.
- **Tall image relayout and click shift** (`TestFixtureCTallImageClickShift`):
  - `#below` link moved from `(8,84)-(50,102)` (old center `(29,93)`) to `(8,270)-(50,287)` (new center `(29,278)`).
  - Clicking old center `(29,93)` triggered no navigation; clicking new center `(29,278)` navigated to `/notes/index.html`.
- **Viewport captures**: [Fixture C reserved tiles](evidence/03/fixture-c-reserved.png) · [Fixture C tall image relayout](evidence/03/fixture-c-tall.png)

#### Font loading probe and upstream gap · P03.11–12

- **Working public path (`ownframe@v0.0.17` + `blinkless@v0.2.2`)**: `@font-face` with inline `data:font/woff2;base64,...` works in-process. Probing with a 1,208-byte BSD-3-Clause WOFF2 subset of `gomono` (`GoMonoProbe`) at `24px` swapped faces from `LiberationSans` (`iiiiii=23.99pt`, `MMMMMM=89.96pt`, `Chapter list=91.04pt`) to `GoMonoProbe` (`iiiiii=64.81pt`, `MMMMMM=64.81pt`, `Chapter list=129.62pt`).
- **Recorded upstream blocker**: `ownframe@v0.0.17` exposes no `Page.SetFont` API and does not forward `blinkless/css.Options.Fetch` or `FontPaths`. `blinkless@v0.2.2` restricts inline `data:` font sources to WOFF2 and ignores `@font-face` `font-weight`/`font-style` descriptors. Until `ownframe` adds a public font registration hook, non-WOFF2 fonts remain validated (`VerifyFont`) and safely fall back to system fonts without failing page render.
- **Fallback and deduplication**: Corrupt or 404 fonts keep fallback text (`LiberationSans`) readable and record each rejected URL once per document (`FontDiagnostics`).

## Dependencies

Use the [navigation owner](02-navigation.md) for final URLs and lifetime. Start with the in-memory transport and [resource fixture](fixtures.md#fixture-c).

[← 02-navigation](02-navigation.md) · [All phases](README.md) · [04-ekuma →](04-ekuma.md)

# Phase 01 · Paint the first page

[All phases](README.md) · [02-navigation →](02-navigation.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Verified on Linux amd64 under Xvfb. [Evidence](#observations)
>
> **Estimated effort** 2–4 developer days for the first desktop host, assuming compatible tags.

## Overview

Open the app offline. A blue card appears with the words **A small reader**. Drag the right edge inward. The paragraph wraps, the card grows and the link stays inside it. Scroll down to **Return to heading**. That is the entire first demo.

## Executive Summary

**Target** · A desktop smoke test that needs no network, JavaScript, tabs or persistence. Begin with [the version matrix](versions.md) and [fixture A](fixtures.md#fixture-a).

### First change

Create the module and a single page adapter. Use the [Go module layout guide](https://go.dev/doc/modules/layout) for the command and internal package split. Keep the full card in the shared fixture so native and headless runs use identical bytes.

### What should be on screen

```text
+---------------------------------------------------+
| Own Browser                                       |
|    +-----------------------------------------+    |
|    | A small reader                          |    |
|    | Keep {{.Title}} exactly as written ...  |    |
|    | Read chapter two                        |    |
|    +-----------------------------------------+    |
|                                                   |
|          (the bottom link is below this view)     |
+---------------------------------------------------+
```

Use a fixed font and scale for comparisons. The wrapping may change with font metrics. Check relative bounds and text content before choosing any pixel tolerance.

### The smallest useful Go test

In `internal/render/page_test.go`, call the [literalPage helper](fixtures.md#fixture-a) with a tiny paragraph first. This isolates the template decision from font wrapping. Copy the helper to the package under test. Use `testing`, `strings` and the public `ownframe` package.

```go
func TestLiteralDocument(t *testing.T) {
	const token = "{{.Title}}"
	page, err := literalPage(t.Context(), "<p>"+token+"</p>")
	if err != nil {
		t.Fatal(err)
	}
	display := page.Probe().Display()
	if display == nil {
		t.Fatal("expected vector paint for a plain paragraph")
	}
	var text strings.Builder
	for _, op := range display.Ops {
		if op.Kind == ownframe.DisplayOpText {
			text.WriteString(op.Text)
		}
	}
	if got := text.String(); got != token {
		t.Fatalf("painted %q, want %q", got, token)
	}
}
```

This test is deliberately limited to one paragraph. For A, record the individual text runs and line positions. A joined string alone cannot detect overlap or clipping. The [tagged probe](https://github.com/chinmay-sawant/ownframe/blob/v0.0.17/page_probe.go) permits a nil display on rasterized pages. If this simple fixture falls back, capture the backend and fallback reason before investigating missing text.

### Go practices for the first change

Keep `cmd/own-browser/main.go` responsible for process startup and failure reporting. Let a `run(ctx) error` function own resources so its deferred cleanup runs before main exits. Keep page creation in `internal/render` so the test can call it without opening a native window. Pass the fixture bytes into that function. This also removes the working directory from the rendering contract.

| Observation | First thing to inspect | Regression check |
|---|---|---|
| Braces vanish on the second document | Options passed to `Page.Load` | Navigate to a different literal token |
| Heading appears twice after resize | Reused display state or duplicate presentation | Compare text operations across two redraws |
| Link moves outside the card | Card bounds and line metrics | Compare both widths with the same font |
| Test passes but the window is blank | Native draw and viewport setup | Capture a native frame separately from probe PNG |

## Phase 1: Render one local document

Once the module is ready, write a failing `TestLiteralDocument` for fixture A and build the smallest page adapter that makes it pass. The first manual demo ends at P01.G. If the release tags disagree, resolve that before designing the address bar.

### 1.1 Prove the dependency set

- [x] P01.01 Create `go.mod` with module path `github.com/chinmay-sawant/own-browser`. Record `GOWORK=off go version` and the minimum toolchain selected for the Ekuma milestone.
- [x] P01.02 Resolve the current release tags on the relevant upstream branches using the [refresh procedure](versions.md#refresh). Save the resolved commit IDs alongside this gate.
- [x] P01.03 Import only the packages used by the first window. Inspect `GOWORK=off go list -m all` after tidy for both Skialess modules, Blinkless and Ebitengine. Explain any change from the requested tags.
- [x] P01.04 Prove that a clean module download works without a sibling checkout, `replace` directive or local workspace. Record `GOWORK=off go mod verify`.
- [x] P01.05 Add `make lint` for formatting and static analysis. Demonstrate a deliberate formatting defect is detected in a disposable copy.
- [x] P01.06 Add `make test` for deterministic Go tests with a documented headless display setup where needed. Fail the target when no intended fixture test runs.

### 1.2 Draw before building the shell

- [x] P01.07 Put fixture A in `testdata/site/index.html`. Load it from the smoke harness with fixed viewport and font inputs.
- [x] P01.08 Create `internal/render` around `ownframe.New` with `StaticHTML: true`. Assert the braces in A appear literally and no template action runs.
- [x] P01.09 Load a second literal document using `ownframe.LoadOptions{StaticHTML: true}`. Prove navigation cannot accidentally switch back to template interpretation.
- [x] P01.10 Assert `Page.Probe().Display()` has the expected heading, link text, relative vertical order and card background. A nil display fails the test.
- [x] P01.11 Open the document using `ownframe.Run` from `cmd/own-browser`. Save a native screenshot at 960 × 640 and inspect the first and last visible lines.
- [x] P01.12 Resize to 480 × 640. Confirm the paragraph wraps within the card and the link remains reachable by scrolling.
- [x] P01.13 Route quit through context cancellation. Verify the process exits without a crash report or a hanging window.

### 1.3 Make the first demo reproducible

- [x] P01.14 Read fixture A from a bundled source at startup. Launch the binary from an unrelated working directory with the network disabled.
- [x] P01.15 Add `TestLiteralReload` with different tokens in consecutive documents. Assert the second display contains only the new token.
- [x] P01.16 Add `TestResizeRoundTrip` for 960 → 480 → 960. Compare the final card and link bounds to the original at scale 1.
- [x] P01.17 Capture a summary of text runs before resizing. Confirm the saved summary stays unchanged when the underlying display is replaced.
- [x] P01.18 Exercise launch failure with a missing fixture in a test loader. Prove the error identifies the input and exits before window startup.

### 1.4 Evidence and exit

Save the two screenshots as `wide.png` and `narrow.png` alongside a short report with viewport, scale, font, selected backend, card bounds and link bounds. Mark the native check pending if only an offscreen picture is available.

- [x] P01.G Run `GOWORK=off go test ./internal/render -run '^TestLiteralDocument$' -count=1 -v`. Attach the named PASS line, selected modules, two frames and both repository check results. If the tag set fails, record the first incompatible symbol before trying a newer revision.

### Observations

Verified 2026-12-25 on the local `feature/first-browser-window` worktree based on `2471ac6`. The evidence below covers this implementation before commit. Only the offline window is in scope. The link targets are present in the display list, but following them belongs to [phase 2](02-navigation.md).

**P01.01–04** · `GOWORK=off go version` reported Go 1.26.12 linux/amd64. Ekuma needs Go 1.27 in phase 4 and is absent from the current build. Git tag and branch comparisons confirmed the [version snapshot](versions.md). The selected versions from `go list -m all` and `go version -m` agreed.

| Module | Selected release | Resolved commit |
|---|---|---|
| OwnFrame | **v0.0.17** | `c81d2044d79a` |
| Blinkless | **v0.2.2** | `6297220baee5` |
| Skialess | **v0.2.0** | `ddcbdfcc2148` |
| Skialess/ebiten | **v0.2.0** | `e3e0c6123bf6` |
| Ebitengine | **v2.10.7** | `a6099c92519d` |

Used the Blinkless v0.2.2 compatibility matrix from the selected Go module. With an empty temporary `GOMODCACHE`, the Go 1.26.12 toolchain downloaded the modules and `go mod verify` reported `all modules verified`. A copy outside the checkout built and passed its tests using this cache with `GOPROXY=off` and `GOWORK=off`. No local replaces were needed.

**P01.05–06 and P01.G** · `make lint` passed formatting and `go vet ./...`. A disposable copy with a misformatted Go file failed the target. A copy with no tests failed with `Missing pass for TestLiteralDocument`.

| Command | Observed result |
|---|---|
| `env -u DISPLAY make test` | Five tests passed under automatic Xvfb |
| `GOWORK=off xvfb-run -a go test ./internal/render -run '^TestLiteralDocument$' -count=1 -v` | `--- PASS: TestLiteralDocument (0.00s)` |
| `GOWORK=off xvfb-run -a go test -race -count=1 ./...` | Both test packages passed. The command package compiled and has no unit tests |
| `GOWORK=off go mod tidy -diff` | No changes |

**P01.07–12 and P01.15–17** · [Renderer tests](../internal/render/page_test.go) read text and fill operations directly. The default template path lost the literal tokens in both creation and reload tests. Enabling static HTML on both paths preserved them. The [fixture](../testdata/site/index.html) selects sans-serif. The display used 0.75 points per CSS pixel. These rectangles use CSS pixels relative to the content area.

| Viewport | Card corners | Paragraph lines | Chapter link corners |
|---|---|---|---|
| 960 × 640 | (24,24) to (936,168) | **1** | (40,134) to (165,152) |
| 480 × 640 | (24,24) to (456,194) | **2** | (40,160) to (165,178) |
| Restored 960 × 640 | (24,24) to (936,168) | **1** | (40,134) to (165,152) |

[Wide](evidence/01/wide.png) · [Narrow](evidence/01/narrow.png) · [Scrolled](evidence/01/scroll.png)

These are native X11 window captures under Xvfb at 96 DPI, scale 1, with software GL requested. They include the 36 px OwnFrame title bar above the 640 px viewport. The card padding sampled at window coordinate (30,68) was RGB (220,236,255) at both widths. Both frames showed **A small reader** through **Read chapter two**, with literal braces intact. Scrolling revealed **Return to heading**. Scrolling back and restoring the original width reproduced the initial PNG byte for byte. No physical GPU, macOS or Windows run is claimed.

**P01.13–14 and P01.18** · Built with `GOWORK=off go build -o "$scratch/own-browser" ./cmd/own-browser`. Ran from an otherwise empty directory inside `unshare -Urn` with Xvfb and no external network interface. Sent SIGINT after the resize sequence. The process exited 0, with an empty log and no crash artifact in the isolated profile. [Fixture tests](../fixture_test.go) compared the embedded bytes from a changed working directory and verified that a missing fixture preserves its filename and `fs.ErrNotExist`.

## Dependencies

Start with [published modules](versions.md). The first window can run without Ekuma. The fixture, toolchain and a desktop display are sufficient.

[All phases](README.md) · [02-navigation →](02-navigation.md)

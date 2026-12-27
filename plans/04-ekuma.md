# Phase 04 · Make JavaScript change the picture

[← 03-resources](03-resources.md) · [All phases](README.md) · [05-events →](05-events.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Passed for the embedded fixtures on Linux under Xvfb
>
> **Estimated effort** 3–6 developer days for the bounded text example.

## Overview

Give two documents identical bytes. Load one from the embedded fixture bundle and the other through the mock network. The first changes **Waiting** to **Ready**. The second stays **Waiting**. Resize both. If the first reverts, the script worked but its edit never became durable document state.

## Executive Summary

**Target** · Display `Ready` from [fixture D1](fixtures.md#fixture-d). Prove the connection from Ekuma to painted text before investing in a general DOM.

### First change

Run [D1’s language-only expression](fixtures.md#fixture-d) in `internal/script` with a deadline. Then register the single document lookup used by D1. Keep cancellation and VM disposal behind this package and check [Ekuma’s host contract](https://github.com/hajimehoshi/ekuma/blob/v0.6.1/README.md#host-api) when updating its pin.

### Follow one assignment through the host

```js
const state = document.getElementById("state");
state.textContent = "Ready";
if (state.textContent !== "Ready") throw Error("write disappeared");
```

| Boundary | Required observation | If missing |
|---|---|---|
| Loader → script owner | Trusted source and current generation | Reject before creating a VM |
| Lookup → wrapper | Two lookups return one object | Inspect handle caching |
| Setter → document | Immediate read sees Ready | Fix the synchronous write before scheduling paint |
| Document → renderer | Current revision produces Ready | Inspect patch result and fallback input |
| Renderer → window | Ready remains after resize | Inspect invalidation and stale source reuse |

### Go practices for a recoverable patch

Use the following as adapter code for the known fixture. The owner has already updated the authoritative document, and `rebuild` serializes that current state as literal HTML. It must preserve the history entry and skip script execution. Keep Ekuma values inside `internal/script`.

```go
type textView struct {
	page    *ownframe.Page
	rebuild func(context.Context) error
}

func (v *textView) paint(ctx context.Context, text string) error {
	edit := ownframe.ElementEdit{Text: &text}
	err := v.page.PatchElement(ctx, "state", edit)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ownframe.ErrPatchRefused):
		return v.rebuild(ctx)
	default:
		return fmt.Errorf("paint state: %w", err)
	}
}
```

An empty string still has a non-nil text pointer. Passing no edit would leave old children behind. Use `errors.Is` so an upstream wrapper cannot turn a recoverable refusal into a fatal error. Capture the failure separately if rebuilding also fails.

### Three ways to break the demo deliberately

1. Supply an unknown element ID. The document returns `null`. Verify a later script still runs after an ordinary exception.
2. Force an adapter refusal after a successful model write. Rebuild once and assert a script-side execution counter remains one.
3. Cancel evaluation in a disposable trusted VM. Discard that VM and create a new one. A subsequent evaluation of `1 + 1` must succeed without recovering any old global.

## Phase 4: Execute one trusted inline script

### 4.1 Isolate the experiment

- [x] P04.01 Add the pinned Ekuma module to `internal/script`. Run the expression in D1 on the selected Go toolchain and verify the exact result.
- [x] P04.02 Require a capability issued only by the embedded fixture loader. Copy identical HTML into the simulated network transport and assert zero VM creation.
- [x] P04.03 Create a fresh VM per script-enabled document. Set a global in one fixture, navigate and verify the next document sees `undefined`.
- [x] P04.04 Pass deadlines into parsing, evaluation and property access. Interrupt a bounded test loop, discard the cancelled VM and run a clean document in a new VM.
- [x] P04.05 Convert ordinary JavaScript exceptions into a diagnostic with source URL and line. Show that a later independent classic script can still run.
- [x] P04.06 Implement a bounded `console.log` sink. Truncate oversized messages and avoid exposing arbitrary Go objects or privileged functions.
- [x] P04.07 Define the first script subset as classic inline blocks at the end of the body in source order. Reject unsupported module and external loads visibly until phase 7.

### 4.2 Prove one mutation end to end

- [x] P04.08 Give the fixture document a lookup table for its actual elements. `document.getElementById("missing")` returns `null`. Keep this adapter private until phase 6.
- [x] P04.09 Wrap the same node with the same JS object on repeated lookup. Use a handle local to the document, independent of the visual box index.
- [x] P04.10 Implement a `textContent` setter and getter. An immediate synchronous read after writing must return the new text, including a literal `<b>` string.
- [x] P04.11 Use `RetainState` and `Page.PatchElement` for a fixed-size known-ID element. Verify a text operation changes in the resulting display.
- [x] P04.12 Treat `ErrPatchRefused` as a request to rebuild from current document state. Force a size change and verify the new text survives refusal, full redraw and resize.
- [x] P04.13 Discard detached document callbacks during navigation. Trigger a queued callback after replacement and confirm it changes neither page.
- [x] P04.14 Inspect before and after frames for D1. Compare visible text against the DOM read and the display operation, including after a resize.

### 4.3 Probe the boundary before expanding the DOM

- [x] P04.15 Add `TestTextClearsChildren`. Write an empty string to a node with a child and verify both DOM and painted child disappear.
- [x] P04.16 Add `TestTextEscapesMarkup`. Write `<b>Ready</b>`, force a rebuild and check the literal brackets are painted.
- [x] P04.17 Collect VM creation counts for embedded, same-named network and redirected resources. Only embedded content may create a VM.
- [x] P04.18 Queue two writes in one script. Verify both synchronous reads and a single final presentation of the latest revision.
- [x] P04.19 Cancel between evaluation and paint. Record that the old document cannot issue a rebuild against the replacement page.

### 4.4 Evidence and exit

Use a side-by-side pair of captures for trusted and network inputs. Include a trace of generation, document revision, patch outcome, rebuild count and script count. Redact script bodies from diagnostics by default.

- [x] P04.G Run `go test ./internal/script ./internal/render -run 'Test(InlineText|PatchFallback|ScriptTrust|CancelledVM)' -count=1 -v`. Record each named result, the cancellation trace, D1 frames and both repository results. A console log alone cannot close this phase.

## Observations

Local changes on 7ed48b1, Go 1.27.5, Xvfb, OwnFrame 85c578f7, Blinkless 23fdf29 and Skialess 2e95b63. The gate command above, `make lint` and `make test` passed.

TestInlineText, TestScriptTrust, TestCancelledVM and TestPatchFallback passed. The 50 ms loop deadline discarded the VM. Reuse returned ErrDisposed and a fresh VM returned 2 with the previous global undefined.

TestHostInlinePixelsAndTrust recorded zero VMs on direct and redirected network loads (generations 1 and 2). Embedded generation 3 ran one script in one VM, applied revision 1 with zero rebuilds and painted Ready. The pre-script content pixels matched the network control. TestHostLiveRefusal forced inline reflow and verified one rebuild and one execution after resize. TestHostD2 cancelled an edit before paint and rejected the old generation after navigation.

[Before](evidence/04/d1-before.png) · [Network](evidence/04/d1-network.png) · [Embedded](evidence/04/d1-embedded.png) · [Desktop](evidence/04/ready.png) · [Resized](evidence/04/resized.png)

## Dependencies

[Phase 1](01-first-window.md) and [the Ekuma version notes](versions.md) are enough for this local slice. Reuse [phase 2](02-navigation.md) document generations once available.

[← 03-resources](03-resources.md) · [All phases](README.md) · [05-events →](05-events.md)

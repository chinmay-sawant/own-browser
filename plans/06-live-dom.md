# Phase 06 · Move a node without losing it

[← 05-events](05-events.md) · [All phases](README.md) · [07-todo-app →](07-todo-app.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Passed for the supported live DOM subset on Linux under Xvfb
>
> **Estimated effort** 1–3 weeks for the first supported subset. Re-estimate after the public API inventory.

## Overview

Two spans share the same HTML ID. Move the first into the second span’s parent, remove it and put it back under a different ID. Its click handler should travel with it. The old position should stop responding as soon as the new frame appears.

## Executive Summary

**Target** · Support [fixture E](fixtures.md#fixture-e) without relying on HTML IDs to identify nodes. Use the [DOM Standard](https://dom.spec.whatwg.org/) for observable behavior.

### Trace the identity problem on paper

| Step from E | Children of left | Children of right | First lookup for `same` |
|---|---|---|---|
| Parse | A | B | A |
| Append A to right | empty | B, A | B |
| Remove A | empty | B | B |
| Rename and reinsert A | A | B | B |

Here **A** and **B** represent handles, independent of the HTML attribute. Preserve a detached node while JavaScript holds a reference. A query result captured before the move keeps its original members. A fresh query follows current tree order.

### Go practices for node identity

Keep the key comparable and small. Store handles in maps and avoid keeping pointers into slices that grow when children are inserted. The following owner issues one monotonically increasing sequence per document.

```go
type nodeKey struct {
	document uint64
	serial   uint64
}

type nodeIDs struct {
	document uint64
	last     uint64
}

func (ids *nodeIDs) issue() nodeKey {
	ids.last++
	return nodeKey{document: ids.document, serial: ids.last}
}
```

Use a separate document sequence that survives tab replacement. A stale key cannot resolve merely because a new tree also has a first element. Registry entries that hold an Ekuma wrapper strongly can keep detached subtrees alive. Measure repeated create/remove cycles before choosing a wrapper lifetime policy. If the engine lacks the necessary lifetime hook, document the cost and limit supported workloads.

### Find the first divergent operation

For each mutation, record the input handle, old and new parent, insertion index and resulting document revision. Apply the operation to a reference full layout and the incremental adapter at the same width. Compare visible text, bounds and hit targets. If changing an ID breaks pixels only after resize, replay just that mutation followed by the resize. Save the shortened sequence.

## Phase 6: Generalize the live document

### 6.1 Establish ownership and identity

- [x] P06.01 Inventory public Blinkless APIs for parsing, traversing and styling an existing tree. Record the actual exported signatures and a minimal caller exercising each before selecting the adapter.
- [x] P06.02 Prove a document with duplicate IDs, text nodes and anonymous elements can map layout hits back to stable nodes. If a public link is missing, capture the repro before choosing an upstream extension.
- [x] P06.03 Make one tree authoritative for JS reads and layout input. If rendering requires a snapshot, rebuild it from that tree and prove it cannot become a second writable source.
- [x] P06.04 Replace the phase 4 ID-only lookup with document-scoped handles. Verify changing an ID leaves object identity intact and duplicate IDs resolve in tree order.
- [x] P06.05 Implement parent, child, sibling and owner-document access. Include a whitespace text node and verify `children` skips it while `childNodes` includes it.
- [x] P06.06 Preserve JS-visible identity and listeners on removal and reinsertion. Release detached wrappers once unreachable and release all document resources on navigation.

### 6.2 Implement DOM operations

- [x] P06.07 Add `querySelector`, `querySelectorAll` and `matches` for a documented selector subset. Test a no-match result, a static NodeList and a syntax error.
- [x] P06.08 Add `createElement`, `createTextNode` and `createDocumentFragment`. A detached subtree must stay absent from the picture until inserted.
- [x] P06.09 Implement append, insert-before, replace and remove through a common mutation path. Reject an ancestor cycle before changing the tree.
- [x] P06.10 Add attribute reads, writes and removal. Distinguish missing, empty and boolean attributes. Reflect ID and class changes into selector queries immediately.
- [x] P06.11 Implement `classList` token operations. Test duplicate tokens, invalid tokens and idempotent forced toggles.
- [x] P06.12 Parse `innerHTML` in its element context. Test entity decoding, mixed content and inert inserted scripts. Keep `textContent` literal.
- [x] P06.13 Add inline style property changes and removal. Confirm an inherited color update affects descendants while unrelated siblings keep their color.
- [x] P06.14 Implement `getComputedStyle` and `getBoundingClientRect` for supported properties and boxes. Compare values after scrolling, mutation and zoom to CSS pixel coordinates.
- [x] P06.15 Queue `MutationObserver` records with target, old value and child changes. Test batching, disconnect and a callback that edits the same node.

### 6.3 Protect rendering correctness

- [x] P06.16 Coalesce related edits through `PatchElements` where the adapter proves equivalence. Compare the batched result to a full render for nested edits and sibling reflow.
- [x] P06.17 Invalidate affected hit regions and accessibility data when a node moves or disappears. Confirm a removed button loses focus and stops accepting clicks.
- [x] P06.18 Compare incremental and full layouts across a deterministic sequence of inserts, text changes and removals. Save the first divergent operation and its seed.

### 6.4 Check mutation atomicity

- [x] P06.19 Attempt to insert a parent below its child. Assert the error leaves both child lists and the document revision unchanged.
- [x] P06.20 Replace a subtree while retaining a reference to one removed child. Verify the child stays readable but no longer participates in hit testing.
- [x] P06.21 Click A before and after the move and check that the same listener counter advances from one to two.
- [x] P06.22 Create a second document with matching serial values. Prove a key from the first resolves to no node in the second.

### 6.5 Evidence and exit

Attach the four rows of E with actual handles and query results, plus rendered frames after the move and reinsertion. Include the smallest replay for any mismatch.

- [x] P06.G Run `go test -race ./internal/document ./internal/render -count=1 -v`. Attach E's identity assertions, before and after display operations, a refusal recovery frame and both repository results.

## Observations

Local changes on 7ed48b1, Go 1.27.5, Xvfb, OwnFrame 85c578f7, Blinkless 23fdf29 and Skialess 2e95b63. The gate command above, `make lint` and `make test` passed.

TestBlinklessLiveDOMBoundary exercised html.Parse, Document.Find, css.Apply and layout.DisplayList. Raw E produced two text operations and zero span boxes. A low-specificity inline-block rule gives supported inline targets boxes and may change wrapping. TestLiveViewIdentity matched E pixels at all four stages. A={3 6}, B={3 10}. The first same lookup returned A, B, B, B. A moved from (6,16.91) to (44.70,16.91) points, disappeared, then returned at (6,16.91) as literal text above B. TestLiveViewReplay matched text, boxes and PNGs across 18 edits with seed 43.

[Moved](evidence/06/move.png) · [Second click](evidence/06/second.png) · [Reinserted](evidence/06/restored.png) · [Exact E](evidence/06/newE.png) · [Refusal recovery](evidence/06/refusal.png)

Computed style covers painted text color, used dimensions and inline declarations. TestHostInputAndLayout verified geometry after mutation and scroll. The native zoom check below completes P06.14 and P06.G.

### Native zoom validation

At `33ff764`, both the P06.G race command and `go test ./internal/shell -run '^TestHostInputAndLayout$' -count=1 -v` passed. The desktop run used Xvfb, a 1280 × 520 window, `-dev` and xdotool. A temporary Go build overlay bound F8 to read `first.getBoundingClientRect()`, `getComputedStyle(first)`, scroll and viewport values in the running fixture VM. [Raw JS measurements](evidence/06/zoom/measurements.json) correspond to the six captures below.

Open **Interactive**, click **Reinsert**, scroll down one wheel step, press Ctrl+= twice and reset with Ctrl+0. The first span grew from 49.77 to 121.85 CSS px. Its height stayed at 26 CSS px. Computed width and height matched the rectangle in every frame. Scrolling by 48 CSS px moved its top from 151 to 103 CSS px.

| Frame | Zoom | Painted bounds in screen pixels (left, top, right, bottom) | Largest edge error |
|---|---:|---|---:|
| [Initial](evidence/06/zoom/initial.png) | 100% | 36, 233, 86, 259 | 0.23 px |
| [Reinserted](evidence/06/zoom/changed.png) | 100% | 36, 233, 158, 259 | 0.15 px |
| [Scrolled](evidence/06/zoom/scrolled.png) | 100% | 36, 185, 158, 211 | 0.15 px |
| [First zoom](evidence/06/zoom/zoom110.png) | 110% | 40, 204, 174, 232 | 0.50 px |
| [Second zoom](evidence/06/zoom/zoom121.png) | 121% | 44, 224, 191, 255 | 0.44 px |
| [Reset](evidence/06/zoom/reset.png) | 100% | 36, 185, 158, 211 | 0.15 px |

The pixel check measured the first band of `#dcecff` background pixels, excluding the right and bottom edges. To predict screen coordinates, add the 82 CSS px toolbar offset to both vertical edges of the viewport-relative rectangle, then multiply all four edges by the zoom factor. Reset restored the scrolled bounds exactly.

## Dependencies

[Phase 4](04-ekuma.md) provides wrapper identity. [Phase 5](05-events.md) provides the listener test. Use [fixture E](fixtures.md#fixture-e) to decide whether the renderer adapter can survive real edits.

[← 05-events](05-events.md) · [All phases](README.md) · [07-todo-app →](07-todo-app.md)

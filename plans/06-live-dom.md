# Phase 06 · Move a node without losing it

[← 05-events](05-events.md) · [All phases](README.md) · [07-todo-app →](07-todo-app.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Open, no implementation evidence yet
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

- [ ] P06.01 Inventory public Blinkless APIs for parsing, traversing and styling an existing tree. Record the actual exported signatures and a minimal caller exercising each before selecting the adapter.
- [ ] P06.02 Prove a document with duplicate IDs, text nodes and anonymous elements can map layout hits back to stable nodes. If a public link is missing, capture the repro before choosing an upstream extension.
- [ ] P06.03 Make one tree authoritative for JS reads and layout input. If rendering requires a snapshot, rebuild it from that tree and prove it cannot become a second writable source.
- [ ] P06.04 Replace the phase 4 ID-only lookup with document-scoped handles. Verify changing an ID leaves object identity intact and duplicate IDs resolve in tree order.
- [ ] P06.05 Implement parent, child, sibling and owner-document access. Include a whitespace text node and verify `children` skips it while `childNodes` includes it.
- [ ] P06.06 Preserve JS-visible identity and listeners on removal and reinsertion. Release detached wrappers once unreachable and release all document resources on navigation.

### 6.2 Implement DOM operations

- [ ] P06.07 Add `querySelector`, `querySelectorAll` and `matches` for a documented selector subset. Test a no-match result, a static NodeList and a syntax error.
- [ ] P06.08 Add `createElement`, `createTextNode` and `createDocumentFragment`. A detached subtree must stay absent from the picture until inserted.
- [ ] P06.09 Implement append, insert-before, replace and remove through a common mutation path. Reject an ancestor cycle before changing the tree.
- [ ] P06.10 Add attribute reads, writes and removal. Distinguish missing, empty and boolean attributes. Reflect ID and class changes into selector queries immediately.
- [ ] P06.11 Implement `classList` token operations. Test duplicate tokens, invalid tokens and idempotent forced toggles.
- [ ] P06.12 Parse `innerHTML` in its element context. Test entity decoding, mixed content and inert inserted scripts. Keep `textContent` literal.
- [ ] P06.13 Add inline style property changes and removal. Confirm an inherited color update affects descendants while unrelated siblings keep their color.
- [ ] P06.14 Implement `getComputedStyle` and `getBoundingClientRect` for supported properties and boxes. Compare values after scrolling, mutation and zoom to CSS pixel coordinates.
- [ ] P06.15 Queue `MutationObserver` records with target, old value and child changes. Test batching, disconnect and a callback that edits the same node.

### 6.3 Protect rendering correctness

- [ ] P06.16 Coalesce related edits through `PatchElements` where the adapter proves equivalence. Compare the batched result to a full render for nested edits and sibling reflow.
- [ ] P06.17 Invalidate affected hit regions and accessibility data when a node moves or disappears. Confirm a removed button loses focus and stops accepting clicks.
- [ ] P06.18 Compare incremental and full layouts across a deterministic sequence of inserts, text changes and removals. Save the first divergent operation and its seed.

### 6.4 Check mutation atomicity

- [ ] P06.19 Attempt to insert a parent below its child. Assert the error leaves both child lists and the document revision unchanged.
- [ ] P06.20 Replace a subtree while retaining a reference to one removed child. Verify the child stays readable but no longer participates in hit testing.
- [ ] P06.21 Click A before and after the move and check that the same listener counter advances from one to two.
- [ ] P06.22 Create a second document with matching serial values. Prove a key from the first resolves to no node in the second.

### 6.5 Evidence and exit

Attach the four rows of E with actual handles and query results, plus rendered frames after the move and reinsertion. Include the smallest replay for any mismatch.

- [ ] P06.G Run `go test -race ./internal/document ./internal/render -count=1 -v`. Attach E's identity assertions, before and after display operations, a refusal recovery frame and both repository results.

## Dependencies

[Phase 4](04-ekuma.md) provides wrapper identity. [Phase 5](05-events.md) provides the listener test. Use [fixture E](fixtures.md#fixture-e) to decide whether the renderer adapter can survive real edits.

[← 05-events](05-events.md) · [All phases](README.md) · [07-todo-app →](07-todo-app.md)

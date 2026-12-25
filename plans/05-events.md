# Phase 05 · Turn a real click into one update

[← 04-ekuma](04-ekuma.md) · [All phases](README.md) · [06-live-dom →](06-live-dom.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Open, no implementation evidence yet
>
> **Estimated effort** 4–8 developer days for click, keyboard, timers and first-frame scheduling.

## Overview

Click **Increment** three times. Press Space and Enter with the button focused. The screen should read **5**. Wait until the window parks, then schedule one timer. The page must wake without a mouse jiggle.

## Executive Summary

**Target** · Drive [fixture D2](fixtures.md#fixture-d) from an actual pointer and keyboard. Use a fake clock for timing assertions.

### First change

Put the clock-driven queue in `internal/loop` and test it without opening a window. Add native input once callback order is reproducible. Run the [Go race detector](https://go.dev/doc/articles/race_detector) while a worker finishes during navigation. It can only detect races on paths the run exercises.

### Trace the event path

Add a wrapper around the D2 button and attach these listeners alongside the counter. Click the button itself. Capture the log, then focus the button using Tab and repeat with Enter.

```js
const outer = document.getElementById("outer");
const inc = document.getElementById("inc");
outer.addEventListener("click", () => console.log("capture"), true);
inc.addEventListener("click", () => console.log("target"));
outer.addEventListener("click", () => console.log("bubble"));
```

When filtering the trace to these three messages, expect `capture → target → bubble`. For the original D2 handler, verify the promise and queued microtask precede the timer. Do not infer ordering between separate handlers and microtasks from a diagram. Record the actual Ekuma job boundary and compare equivalent native and script-triggered activations separately.

### Go practices for clocks and callbacks

Keep due work on the loop. A timer entry carries a document generation and a handle. Take a snapshot of the current frame callbacks before invoking any of them. A callback can cancel another scheduled callback or schedule a new one.

```go
type frameQueue struct {
	order []uint64
	live  map[uint64]func(time.Time)
}

func (q *frameQueue) fire(now time.Time) {
	batch := q.order
	q.order = []uint64{}
	for _, id := range batch {
		fn, ok := q.live[id]
		if !ok {
			continue
		}
		delete(q.live, id)
		fn(now)
	}
}
```

Create the map when constructing the queue. Allocate unique IDs for the document lifetime. Cancellation deletes the ID from `live`. When a callback navigates, clear the departing document's live entries before processing another callback. All callbacks in a single frame receive the same timestamp. Convert that timestamp to elapsed document time at the JS boundary.

| At fake time | Action | Check |
|---|---|---|
| 0 ms | Queue A and B | No callbacks during registration |
| 16 ms | A cancels B and queues C | Only A fires |
| 32 ms | Advance again | C fires exactly once |
| 48 ms | No new work | No redraw requested by the queue |

For native scheduling, inspect [Page.WantFrameAt](https://github.com/chinmay-sawant/ownframe/blob/v0.0.17/page.go) and request the earliest future deadline. Moving a timer earlier must wake the loop sooner. Test a worker completion arriving after the window parks. Keep that wake-up mechanism separate from calling page methods on a worker.

## Phase 5: Deliver events and schedule page work

### 5.1 Bridge input

- [ ] P05.01 Map pointer coordinates through viewport offset, scroll, scale and clipping to the deepest hit node. Test an overlapping child and a scrolled link.
- [ ] P05.02 Implement `addEventListener` and `removeEventListener` with listener identity and capture matching. Check duplicate registration and removal during dispatch.
- [ ] P05.03 Build a stable event path. Assert capture, target and bubble order with nested listeners, including `target` and `currentTarget`.
- [ ] P05.04 Implement `once` and propagation stops. Verify the first callback can remove itself without skipping unrelated listeners.
- [ ] P05.05 Dispatch a cancelable click before following an anchor. `preventDefault()` suppresses one navigation while uncancelled activation follows exactly once.
- [ ] P05.06 Route focus, blur, keydown, keyup, input and change through the focused control. Check a typed character reaches the value before the input listener reads it.
- [ ] P05.07 Activate the counter using Space and Enter. Verify each activation increments once and Ctrl+L always remains a shell command.

### 5.2 Define event loop ownership

- [ ] P05.08 Serialize VM entry, document mutations and rendering on the owning loop. Network and clock workers post messages with the document generation.
- [ ] P05.09 Characterize Ekuma's promise job draining at the outermost host call. Compare the D2 order with a reference browser before implementing `queueMicrotask`.
- [ ] P05.10 Implement `setTimeout` and `clearTimeout` using a monotonic clock. Check zero-delay callbacks run after the current task and cancelled handles never fire.
- [ ] P05.11 Implement `setInterval` and cancellation inside a callback. Bound catch-up after a long pause and test closing a tab with an active interval.
- [ ] P05.12 Implement `requestAnimationFrame` and cancellation. Callbacks queued from a frame run on the next frame with a fresh timestamp.
- [ ] P05.13 Coalesce pending document writes before paint. A synchronous geometry read must flush pending layout changes without presenting a half-updated frame.
- [ ] P05.14 Wake the parked window on the next timer or network completion. Measure idle updates with no timers and verify a single delayed update needs no pointer movement.
- [ ] P05.15 Dispatch `DOMContentLoaded` once after parsing and eligible scripts. Dispatch `load` after participating resources settle, including failures. Verify order with a delayed image.
- [ ] P05.16 Deliver scroll and resize events using the latest viewport values. Test listener mutations do not recurse indefinitely in the same frame.

### 5.3 Find double delivery and missed wakeups

- [ ] P05.17 Add `TestFrameQueueReentry` using the four fake timestamps above. Verify B never fires and C sees 32 ms.
- [ ] P05.18 Record a physical activation ID at the input boundary. Confirm pointer up and button default activation do not both increment D2.
- [ ] P05.19 Schedule a 500 ms timer then insert a 10 ms timer. Assert the next requested deadline moves forward to 10 ms.
- [ ] P05.20 Navigate during a capture listener. Confirm the disposed document causes no callback against the new document.
- [ ] P05.21 Throw from one listener while a second records its invocation. Inspect the reported error and verify subsequent input still works.

### 5.4 Evidence and exit

Save the input source, target, listener path, callback order, document generation and last presented count. Use a fake clock for ordering and a separate desktop run for actual wakeups. A call to the pure queue cannot prove the window wakes.

- [ ] P05.G Run `go test -race ./internal/loop ./internal/script ./internal/shell -count=1 -v`. Attach the ordered callback trace, three-click frame showing 3, keyboard frame showing 5, and both repository results.

## Dependencies

[Phase 4](04-ekuma.md) supplies the VM and write path. [Phase 2](02-navigation.md) supplies the shell. Begin with [D2](fixtures.md#fixture-d) before adding nested event targets.

[← 04-ekuma](04-ekuma.md) · [All phases](README.md) · [06-live-dom →](06-live-dom.md)

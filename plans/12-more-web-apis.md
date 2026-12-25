# Phase 12 · Choose the next API from a real page

[← 11-release](11-release.md) · [All phases](README.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Open, no implementation evidence yet
>
> **Estimated effort** Estimate one selected capability after reproducing the gap. The whole list has no delivery date.

## Overview

A page stays blank below the fold. Its images have data attributes and its script checks `IntersectionObserver`. Before adding an API, verify the page loads when its own fallback requests the same image. That separates a missing notification from a broken decoder or blocked URL.

## Executive Summary

**Target** · Choose one workload at a time. These are separate future projects. None blocks the first static reader or trusted counter.

### Worked example for a lazy image

In a 320 px tall viewport put a 32 px tile below a 640 px spacer. Begin with no source URL. Serve `tile.png` from the controlled fixture transport.

```html
<div style="height:640px"></div>
<img id="tile" width="32" height="32" data-src="tile.png" alt="Tile">
<script>
  const image = document.getElementById("tile");
  const watch = new IntersectionObserver(entries => {
    for (const entry of entries) {
      if (!entry.isIntersecting) continue;
      entry.target.src = entry.target.getAttribute("data-src");
      watch.unobserve(entry.target);
    }
  });
  watch.observe(image);
</script>
```

Check first that `img.src` assignment triggers a resource request independently of the observer. Scroll until the tile has visible area. Hold the response, scroll away and return. Expect a single original request and a green tile after delivery. Dispose the page and verify the observer cannot wake its replacement.

### Go practices for deferred notifications

Separate geometry sampling from running JavaScript. Keep the previous observation as a value and decide whether a callback is needed before the next delivery step. This predicate covers only the initial delivery and a change in visibility. A full implementation also compares threshold indices and root geometry.

```go
type visibility struct {
	sampled      bool
	intersecting bool
}

func (v *visibility) observe(next bool) bool {
	changed := !v.sampled || v.intersecting != next
	v.sampled = true
	v.intersecting = next
	return changed
}
```

For `false, false, true, true, false` the predicate queues deliveries at samples 1, 3 and 5. The script above unsubscribes on its first true sample, so it should receive only the first two of those deliveries. Test the predicate separately from the subscription map.

### Choose the smallest consumer

| If a page needs | Prove first | Include a failure case |
|---|---|---|
| Observers | One transition in a nested scroll container | Disconnect before queued delivery |
| Workers or Wasm | An isolated calculation with a deterministic result | Cancel on navigation |
| Canvas or WebGL | A fixed frame with known colors | Lost device or denied readback |
| Storage or sockets | One transaction or echo | Abort or close while waiting |
| Media, frames or WebRTC | A controlled source with explicit permission | Denial or revocation |

## Phase 12: Add later capabilities on demonstrated demand

### 12.1 Extend APIs with one testable consumer each

- [ ] P12.01 Implement `ResizeObserver` for a responsive card. Verify size delivery, disconnect and loop protection.
- [ ] P12.02 Implement `IntersectionObserver` for lazy loading in a clipped scrolling pane. Check threshold crossings and root margins.
- [ ] P12.03 Add brokered WebSockets for a local echo client. Test origin, close ordering, backpressure and tab teardown.
- [ ] P12.04 Add IndexedDB for an offline list. Test transaction rollback, upgrade, quota and profile separation across restart.
- [ ] P12.05 Add Canvas 2D for a local chart. Compare text and image output, including a blocked readback after a cross-origin image.
- [ ] P12.06 Add dedicated workers for a CPU-bound fixture. Verify message copying, isolation and termination on navigation.
- [ ] P12.07 Evaluate WebAssembly in a restricted child. Use an arithmetic fixture and prove CPU and memory limits survive module execution.
- [ ] P12.08 Evaluate audio and video with licensed local samples. Check user activation, pause, seek, tab close and decoder isolation.
- [ ] P12.09 Evaluate WebGL with a small original scene. Verify device loss, bounded allocations and no stale data after context recreation.
- [ ] P12.10 Evaluate WebRTC with a controlled loopback fixture only after permission review. Verify denied capture, revocation and resource teardown.
- [ ] P12.11 Evaluate cross-origin frames with two controlled origins. Verify denied DOM reads, scoped messages and independent child teardown.

### 12.2 Evaluate the observer example when selected

- [ ] P12.12 Verify that assigning a controlled image source directly works before introducing the observer.
- [ ] P12.13 Run the five-sample sequence with and without unsubscribe. Compare delivery indices and request counts.
- [ ] P12.14 Repeat with an independently scrolling ancestor. Confirm the tile stays unloaded while clipped by the ancestor.
- [ ] P12.15 Disconnect before the first visible sample is queued. Confirm no loader request is made.

### 12.3 Evidence and exit

Keep the lazy-image rows conditional on selecting that API. For a different feature, use the corresponding consumer above and record its own scope. Do not mark the entire backlog complete after a single working example.

- [ ] P12.G For each selected API, record the motivating workload, threat review, focused command, consumer result, native artifact and both repository results. Leave the phase open while any selected item lacks evidence.

## Dependencies

Use [phase 10](10-compatibility.md) to identify the missing behavior. Reuse [the isolation review](09-isolation.md) for each new process, device or origin access.

[← 11-release](11-release.md) · [All phases](README.md)

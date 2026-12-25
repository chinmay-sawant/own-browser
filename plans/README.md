# Own Browser / Desktop preview - Phase-wise implementation checklist

> **Parent:** [Own Browser](https://github.com/chinmay-sawant/own-browser) · Root implementation plan
>
> **Status:** Planning only. No executable, dependency lock, browser test or benchmark exists yet.
>
> **Estimated effort:** One experienced Go developer working full time could spend 2–4 weeks on the static reader and another 4–8 weeks reaching trusted interactive examples. Re-estimate after phases 1 and 4. Allow several more months for site compatibility and isolation. No date for general browsing.

---

## Overview

The first useful result is a desktop window that opens a document, paints its text and styles, and follows a relative link. Build that before creating a JavaScript runtime. The second result is a button whose own script changes its painted label. The third is a small application that loads JSON, edits a list and stops pending requests when the user leaves.

This file owns all work and status. [Version notes](versions.md) record what upstream published. [Fixtures](fixtures.md) give exact inputs, expected pictures, traces and measurement commands. Paths outside `plans/` below are proposed paths in this repository. Commands describe future checks.

## Executive Summary

| Order | Deliverable | Deciding observation |
|---|---|---|
| [1](#phase-1) | **First window** | A literal document renders with the proposed published modules |
| [2](#phase-2) | **Static reader** | Enter a URL, follow a relative link and return to the same scroll position |
| [3](#phase-3) | **Resources** | Delayed CSS and images appear in the right document |
| [4](#phase-4) | **Scripted text** | One trusted inline script changes actual pixels |
| [5](#phase-5) | **Interaction** | A native click runs page code exactly once |
| [6](#phase-6) | **Live DOM** | A page creates, moves and removes nodes without losing identity |
| [7](#phase-7) | **Application** | A local todo app loads JSON and submits a form |
| [8](#phase-8) | **Sessions** | Two tabs share only permitted state |
| [9](#phase-9) | **Isolation** | A hostile test page cannot reach host capabilities or hang the shell |
| [10](#phase-10) | **Compatibility** | Report exactly which web tests and application flows pass |
| [11](#phase-11) | **Preview decision** | Reproduce results from a clean checkout and state the supported trust level |
| [12](#phase-12) | **Later capabilities** | Add individual features only when a named workload needs them |

### What owns what

| Owner | Responsibility | Boundary |
|---|---|---|
| `cmd/own-browser` and `internal/shell` | Native window, trusted address bar, focus, history controls, errors | A page cannot paint over the address bar or handle shell shortcuts |
| `internal/navigation` and `internal/resource` | URL, response, request cancellation, document generation | Return immutable results to the owning loop |
| `internal/document` | Stable node handles, traversal and mutation | One authoritative tree. A display list is disposable |
| `internal/render` | Adapt the document to Blinkless layout and Skialess replay through public APIs | Start with OwnFrame. Prove each required public operation before expanding the adapter |
| `internal/script` and `internal/loop` | Ekuma VM, bindings, event dispatch and scheduling | One owner per active document. No VM values in network goroutines |
| `internal/policy` and later `internal/broker` | Decide which resource or capability a document can access | Enforce restrictions outside the script's reach |

Keep browser-specific behavior here. OwnFrame stays usable without JavaScript. Do not import any sibling module's `internal/` packages. Where a public hook is missing, capture the smallest failing example, identify the owning repository and link the upstream request beside that row.

### Evidence rules

- `[ ]` means unstarted or unproven. `[x]` requires implementation and a passing check on the cited revision. `[~]` requires a reason, owner and next gate. A postponed feature stays open until that decision is recorded.
- Keep the row ID when editing. Append the commit, command, result and artifact link to the row or its phase gate. Record failures alongside the next action. A moved row gets one pointer to its new owner.
- For every phase with code, run `make lint` and `make test` from the repository root. Record both outcomes at the phase gate. Leave the gate open if either fails. Documentation-only edits require neither command.
- Use deterministic fixtures first. For visible behavior compare the expected result, the actual display operations and a directly inspected native frame. Record web preview and native results separately. An unreachable window stays unverified.
- Keep trusted fixtures separate from remote documents. Through phase 8, the script runner accepts only embedded test resources. External content stays script-free. Until phase 9, limit network smoke checks to selected test URLs in a disposable environment. Even without scripts, a remote file can exercise parsers and decoders. A successful fixture cannot authorize arbitrary web scripts.
- A gate covers its preceding rows and cited checks. Start with the first open prerequisite. Do not count dependency tags, example code or this plan as proof of working features.

<a id="phase-1"></a>
## Phase 1: Render one local document

**Target** · A desktop smoke test that needs no network, JavaScript, tabs or persistence. Begin with [the version matrix](versions.md) and [fixture A](fixtures.md#fixture-a).

Once the module is ready, write a failing `TestLiteralDocument` for fixture A and build the smallest page adapter that makes it pass. The first manual demo ends at P01.G. If the release tags disagree, resolve that before designing the address bar.

### 1.1 Prove the dependency set

- [ ] P01.01 Create `go.mod` with module path `github.com/chinmay-sawant/own-browser`. Record `GOWORK=off go version` and the minimum toolchain selected for the Ekuma milestone.
- [ ] P01.02 Resolve the current release tags on the relevant upstream branches using the [refresh procedure](versions.md#refresh). Save the resolved commit IDs alongside this gate.
- [ ] P01.03 Import only the packages used by the first window. Inspect `GOWORK=off go list -m all` after tidy for both Skialess modules, Blinkless and Ebitengine. Explain any change from the requested tags.
- [ ] P01.04 Prove that a clean module download works without a sibling checkout, `replace` directive or local workspace. Record `GOWORK=off go mod verify`.
- [ ] P01.05 Add `make lint` for formatting and static analysis. Demonstrate a deliberate formatting defect is detected in a disposable copy.
- [ ] P01.06 Add `make test` for deterministic Go tests with a documented headless display setup where needed. Fail the target when no intended fixture test runs.

### 1.2 Draw before building the shell

- [ ] P01.07 Put fixture A in `testdata/site/index.html`. Load it from the smoke harness with fixed viewport and font inputs.
- [ ] P01.08 Create `internal/render` around `ownframe.New` with `StaticHTML: true`. Assert the braces in A appear literally and no template action runs.
- [ ] P01.09 Load a second literal document using `ownframe.LoadOptions{StaticHTML: true}`. Prove navigation cannot accidentally switch back to template interpretation.
- [ ] P01.10 Assert `Page.Probe().Display()` has the expected heading, link text, relative vertical order and card background. A nil display fails the test.
- [ ] P01.11 Open the document using `ownframe.Run` from `cmd/own-browser`. Save a native screenshot at 960 × 640 and inspect the first and last visible lines.
- [ ] P01.12 Resize to 480 × 640. Confirm the paragraph wraps within the card and the link remains reachable by scrolling.
- [ ] P01.13 Route quit through context cancellation. Verify the process exits without a crash report or a hanging window.

### 1.3 Gate

- [ ] P01.G Run `GOWORK=off go test ./internal/render -run '^TestLiteralDocument$' -count=1 -v`. Attach the named PASS line, selected modules, two frames and both repository check results. If the tag set fails, record the first incompatible symbol before trying a newer revision.

<a id="phase-2"></a>
## Phase 2: Navigate between static pages

**Target** · Open the two pages in [fixture B](fixtures.md#fixture-b) from an address bar. Use injected fixture responses so CI never depends on a live website.

### 2.1 Define trust before requests

- [ ] P02.01 Define separate request sources for embedded fixtures, typed network URLs and links in content. A page cannot select the trusted fixture transport by writing a special URL.
- [ ] P02.02 Parse absolute HTTP(S) URLs in `internal/navigation`. Reject credentials, control characters, malformed hosts and unsupported schemes before issuing a request.
- [ ] P02.03 Put TLS verification and destination policy in `internal/resource`. Verify bad certificates, private destinations and HTTPS downgrades fail. Never disable certificate validation to make a fixture pass.
- [ ] P02.04 Check each redirect and the actual connected address against policy. Use an injected resolver and dialer to exercise address changes without touching private services.
- [ ] P02.05 Bound redirect count, header size, decompressed document bytes and elapsed time. Test the exact limit and one over for each bound.
- [ ] P02.06 Keep remote script tags, event attributes, script URLs, plugins and embedded browsing contexts inert. Verify that a remote page containing the counter from D produces no callbacks.
- [ ] P02.07 Disable file picking, external handlers, host IPC and automatic downloads in the content view. A fabricated `data-action` must never invoke a privileged shell action.

### 2.2 Make navigation transactional

- [ ] P02.08 Return final response URL, status, repeated headers, MIME type and bounded body from the loader. Test the final URL after a redirect chain. See [OwnFrame limits](versions.md#integration).
- [ ] P02.09 Choose document decoding for UTF-8, BOM and supported declared charsets. Test a non-ASCII heading and an unsupported encoding with an explicit error.
- [ ] P02.10 Commit HTML on supported responses, including a readable 404 body. Route connection failure and unsupported content types to distinct shell errors.
- [ ] P02.11 Resolve links against the final URL and first valid document base. Test sibling, parent, root, fragment, query and scheme-relative references from B.
- [ ] P02.12 Assign a monotonic navigation ID to each provisional load. Cancel the previous load on replacement. Delay A until after B commits and prove B keeps its title, URL and pixels.
- [ ] P02.13 Store committed URL, title and scroll offset in a browser history entry. A failed provisional load must leave the last committed entry intact.
- [ ] P02.14 Make Back and Forward restore the chosen entry. Test A → B → Back → C truncates B and makes Forward unavailable.
- [ ] P02.15 Treat fragment changes as same-document navigation. Test scroll to an anchor and confirm the transport's document request count stays constant.
- [ ] P02.16 Make Reload replace the current entry and Stop cancel only pending work. Check stack length and pending state after both actions.

### 2.3 Wire the native reader

- [ ] P02.17 Prototype separate chrome and content viewports with public OwnFrame APIs. Prove clipping and pointer translation with a page containing a fixed header. If composition is unavailable, document the missing hook before adding controls.
- [ ] P02.18 Bind Ctrl+L and Enter to edit and submit the address. Keep the final committed origin visible when content owns focus.
- [ ] P02.19 Translate anchor hit tests to raw `href` values before URL resolution. Prove a relative link works despite OwnFrame's absolute-link callback filter.
- [ ] P02.20 Wire Back, Forward, Reload and Stop buttons to the same navigation operations as their keyboard shortcuts. Verify button state at both history boundaries.
- [ ] P02.21 Exercise wheel scrolling, focus traversal and keyboard activation after resize. Compare the clicked target to the painted anchor bounds.
- [ ] P02.22 Run a separate manual `https://example.com/` smoke check with scripting disabled. Record the actual status, final URL and screenshot or mark the network check blocked.

### 2.4 Gate

- [ ] P02.G Run `go test ./internal/navigation ./internal/resource ./internal/shell -count=1 -v`. Attach B's request log, the late-response trace, native Back/Forward frames and both repository results. A live-site outage does not establish a renderer failure.

<a id="phase-3"></a>
## Phase 3: Load stylesheets, images and fonts

**Target** · Reproduce [fixture C](fixtures.md#fixture-c), including reversed arrival order. Start with the resources that affect the first visible frame.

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

### 3.3 Gate

- [ ] P03.G Run `go test -race ./internal/resource ./internal/render -count=1 -v`. Attach request order, final color, image samples and two viewport captures with both repository results. This is the first static reader milestone.

<a id="phase-4"></a>
## Phase 4: Execute one trusted inline script

**Target** · Display `Ready` from [fixture D1](fixtures.md#fixture-d). Prove the connection from Ekuma to painted text before investing in a general DOM.

### 4.1 Isolate the experiment

- [ ] P04.01 Add the pinned Ekuma module to `internal/script`. Run the expression in D1 on the selected Go toolchain and verify the exact result.
- [ ] P04.02 Require a capability issued only by the embedded fixture loader. Copy identical HTML into the simulated network transport and assert zero VM creation.
- [ ] P04.03 Create a fresh VM per script-enabled document. Set a global in one fixture, navigate and verify the next document sees `undefined`.
- [ ] P04.04 Pass deadlines into parsing, evaluation and property access. Interrupt a bounded test loop, discard the cancelled VM and run a clean document in a new VM.
- [ ] P04.05 Convert ordinary JavaScript exceptions into a diagnostic with source URL and line. Show that a later independent classic script can still run.
- [ ] P04.06 Implement a bounded `console.log` sink. Truncate oversized messages and avoid exposing arbitrary Go objects or privileged functions.
- [ ] P04.07 Define the first script subset as classic inline blocks at the end of the body in source order. Reject unsupported module and external loads visibly until phase 7.

### 4.2 Prove one mutation end to end

- [ ] P04.08 Give the fixture document a lookup table for its actual elements. `document.getElementById("missing")` returns `null`. Keep this adapter private until phase 6.
- [ ] P04.09 Wrap the same node with the same JS object on repeated lookup. Use a handle local to the document, independent of the visual box index.
- [ ] P04.10 Implement a `textContent` setter and getter. An immediate synchronous read after writing must return the new text, including a literal `<b>` string.
- [ ] P04.11 Use `RetainState` and `Page.PatchElement` for a fixed-size known-ID element. Verify a text operation changes in the resulting display.
- [ ] P04.12 Treat `ErrPatchRefused` as a request to rebuild from current document state. Force a size change and verify the new text survives refusal, full redraw and resize.
- [ ] P04.13 Discard detached document callbacks during navigation. Trigger a queued callback after replacement and confirm it changes neither page.
- [ ] P04.14 Inspect before and after frames for D1. Compare visible text against the DOM read and the display operation, including after a resize.

### 4.3 Gate

- [ ] P04.G Run `go test ./internal/script ./internal/render -run 'Test(InlineText|PatchFallback|ScriptTrust|CancelledVM)' -count=1 -v`. Record each named result, the cancellation trace, D1 frames and both repository results. A console log alone cannot close this phase.

<a id="phase-5"></a>
## Phase 5: Deliver events and schedule page work

**Target** · Drive [fixture D2](fixtures.md#fixture-d) from an actual pointer and keyboard. Use a fake clock for timing assertions.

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

### 5.3 Gate

- [ ] P05.G Run `go test -race ./internal/loop ./internal/script ./internal/shell -count=1 -v`. Attach the ordered callback trace, three-click frame showing 3, keyboard frame showing 5, and both repository results.

<a id="phase-6"></a>
## Phase 6: Generalize the live document

**Target** · Support [fixture E](fixtures.md#fixture-e) without relying on HTML IDs to identify nodes. Use the [DOM Standard](https://dom.spec.whatwg.org/) for observable behavior.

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

### 6.4 Gate

- [ ] P06.G Run `go test -race ./internal/document ./internal/render -count=1 -v`. Attach E's identity assertions, before and after display operations, a refusal recovery frame and both repository results.

<a id="phase-7"></a>
## Phase 7: Run a small application with external scripts and JSON

**Target** · Complete [fixture F](fixtures.md#fixture-f) entirely from a trusted embedded origin. The [HTML processing model](https://html.spec.whatwg.org/multipage/webappapis.html) and [Fetch Standard](https://fetch.spec.whatwg.org/) define the reference behavior.

### 7.1 Load executable resources in order

- [ ] P07.01 Resolve external classic scripts through the same policy and byte limits as other resources. A redirect out of the fixture origin must fail before evaluation.
- [ ] P07.02 Implement parser-blocking classic scripts. A script placed between two elements must see the first element and be unable to find the second yet.
- [ ] P07.03 Preserve order for deferred scripts despite reversed completion. Run a ready async script independently. Capture each trace relative to `DOMContentLoaded`.
- [ ] P07.04 Preload a bounded ES module graph before entering Ekuma's synchronous module loader. Key by resolved URL and test duplicate imports, cycles and missing modules.
- [ ] P07.05 Expose `window`, `document`, a minimal `navigator`, `location` and `history`. Assert `window === globalThis` and prevent the page from forging the displayed origin.
- [ ] P07.06 Implement `URL` and `URLSearchParams` for the supported subset. Check repeated keys, spaces, percent encoding and resolution against the document base.
- [ ] P07.07 Add same-origin `pushState`, `replaceState` and `popstate`. Verify the document survives traversal and a cross-origin state URL is rejected.

### 7.2 Bind networking and forms

- [ ] P07.08 Build `fetch` around a VM promise and asynchronous request. Resolve on the owning loop and discard responses from a previous document.
- [ ] P07.09 Expose response status, `ok`, filtered headers, `text()` and `json()`. Test a readable 404, invalid JSON and a second attempt to consume the same body.
- [ ] P07.10 Wire cancellation to `AbortController`. Assert one rejection and transport cleanup on abort. Reject disallowed origins before a request leaves the fixture network.
- [ ] P07.11 Implement asynchronous XHR through the same loader. Verify ready-state ordering, timeout, abort and network failure. Explicitly reject synchronous mode in this subset.
- [ ] P07.12 Bind input value, checked state, selected options and disabled controls. Confirm the visible field, JS value and submitted data agree.
- [ ] P07.13 Implement cancelable submit and `FormData` from successful controls. Check duplicate names, unchecked boxes, disabled fields and the active submitter.
- [ ] P07.14 Encode GET queries and URL-encoded POST bodies. Verify Enter submission, cancellation and no duplicate delivery after re-render.

### 7.3 Gate

- [ ] P07.G Run `go test -race ./internal/... -run 'Test(Todo|ScriptOrder|Fetch|Form|HistoryState)' -count=1 -v`. Record F's exact request counts, rendered list, failure and retry behavior, and both repository results. This is the trusted interactive milestone.

<a id="phase-8"></a>
## Phase 8: Manage tabs, sessions and browser controls

**Target** · Open two fixture origins in separate tabs. Use [fixture G](fixtures.md#fixture-g) to prove what survives a switch, a reload, a close and a restart.

### 8.1 Keep tab state independent

- [ ] P08.01 Move navigation, focus, pending work and VM ownership into a tab object. Give tabs stable IDs independent of display order.
- [ ] P08.02 Switch between documents with different scroll positions and unsent input. Restore each position, caret and active control without replaying scripts.
- [ ] P08.03 Cancel all tab work on close. Close the active tab during a fetch and prove the adjacent tab receives no callback.
- [ ] P08.04 Throttle hidden tab animation work. A restored tab must repaint current state without replaying a hidden backlog.
- [ ] P08.05 Wire new, close, next and previous tab commands. Verify focus stays in the address bar for a blank tab and shell controls remain keyboard accessible.
- [ ] P08.06 Persist explicit bookmarks with safe display text. Confirm deleting a bookmark still removes it after restart. Exclude credentials from stored URLs.

### 8.2 Scope browser storage

- [ ] P08.07 Define canonical origin and profile keys in `internal/policy`. Test default ports, distinct schemes and a different port on the same hostname.
- [ ] P08.08 Add a session cookie jar with domain, path, expiry, Secure, HttpOnly and SameSite handling. Test server visibility separately from `document.cookie` visibility.
- [ ] P08.09 Implement bounded `localStorage` per origin and profile. Verify the same origin in a second tab observes saved values and another origin cannot.
- [ ] P08.10 Implement `sessionStorage` per origin and top-level tab. Test reload, an independently opened tab and final tab close.
- [ ] P08.11 Handle quota exhaustion and failed disk writes without partially replacing previous state. Verify a clear-site-data action removes only the selected origin's records.
- [ ] P08.12 Add a partitioned HTTP cache respecting freshness, `Vary`, validators and `no-store`. Confirm 304 reuse and separate authenticated representations.
- [ ] P08.13 Verify an ephemeral profile leaves no history, cookie, cache or storage data in a clean temporary profile directory after exit.

### 8.3 Gate

- [ ] P08.G Run `go test -race ./internal/shell ./internal/session ./internal/resource -count=1 -v`. Attach G's observations across tabs and restarts, request counts for cache hits and misses, and both repository results.

<a id="phase-9"></a>
## Phase 9: Establish the boundary for untrusted content

**Target** · Keep arbitrary page scripts disabled until a supported OS has passed all applicable checks and a security review. An Ekuma context deadline alone cannot bound process memory. See [Ekuma execution limits](https://github.com/hajimehoshi/ekuma#execution-limits) and the [same-origin policy](https://developer.mozilla.org/en-US/docs/Web/Security/Same-origin_policy).

### 9.1 Separate privileges

- [ ] P09.01 Write a threat model in `documentation/security.md` covering malicious HTML, CSS, fonts, images, redirects, scripts, renderer crashes and spoofed browser controls. Name a test or explicit exclusion per boundary.
- [ ] P09.02 Define a narrow, versioned protocol between the browser and a renderer child. Reject malformed, oversized, stale and cross-tab messages before handling payloads.
- [ ] P09.03 Have the browser assign document identity and origin. Reject a renderer request claiming another document's origin, storage key or permission.
- [ ] P09.04 Run untrusted parsing, decoding, layout and script execution in a restricted process. Validate any paint or pixel buffers received by the trusted shell.
- [ ] P09.05 Give the child no inherited credentials, arbitrary file handles, ambient network access or process launch capability. Verify denials on the first supported OS with disposable test resources.
- [ ] P09.06 Enforce OS-level CPU and memory limits plus a parent watchdog. A bounded test child that overruns its budget must terminate without killing the shell or another tab.
- [ ] P09.07 Handle child exit with a visible crashed-tab state. Retry with a new child and generation. Reject stale messages from the old one.
- [ ] P09.08 Fail closed if sandbox setup is unavailable. Test that unsupported hosts keep remote scripting disabled, including after a configuration change.

### 9.2 Enforce web policy in the broker

- [ ] P09.09 Route every requested resource through the browser broker, including stylesheet imports, fonts, script modules, fetch and XHR. Reapply destination policy at each redirect.
- [ ] P09.10 Enforce origin checks for document reads and navigation. Keep frames disabled until parent and child origins, permissions and messaging have explicit tests.
- [ ] P09.11 Implement CORS request modes, preflight and response filtering. Test denied reads, allowed reads, missing credentials permission and disallowed wildcard credentials.
- [ ] P09.12 Enforce supported Content Security Policy directives before loading or executing content. Refuse remote script execution when a required policy cannot be enforced.
- [ ] P09.13 Reject active mixed content and invalid TLS chains. Verify errors appear in trusted UI and a redirect cannot retain an obsolete secure indicator.
- [ ] P09.14 Default clipboard, camera, microphone, geolocation, file access and notifications to denied. Confirm a synthetic event cannot grant user activation.
- [ ] P09.15 Add opt-in downloads behind trusted confirmation. Use a user-selected destination and verify no implicit overwrites, directory escapes or automatic launch.
- [ ] P09.16 Scrub secrets from console exports, crash reports and network logs. Check seeded fake credentials never appear in release artifacts.
- [ ] P09.17 Fuzz URL handling, fragment parsing, mutation validation and IPC decoding with bounded local inputs. Save minimized failures as regression cases.

### 9.3 Gate

- [ ] P09.G Run `go test -race ./internal/policy ./internal/broker ./internal/isolation -count=1 -v` and the native sandbox suite per OS. Record OS, policy, denied capabilities, resource-limit behavior, independent review findings and both repository results. An untested OS stays in restricted mode.

<a id="phase-10"></a>
## Phase 10: Measure web compatibility and usability

**Target** · A reproducible result for a named corpus. Local tests can start as each feature lands. Only run untrusted content within the boundary established in phase 9.

### 10.1 Compare real behavior

- [ ] P10.01 Pin a [Web Platform Tests](https://web-platform-tests.org/running-tests/) revision. List selected IDs for DOM nodes, events, HTML parsing, timers, URL, fetch and CSS reftests in `testdata/wpt/manifest.json`.
- [ ] P10.02 Implement a harness that distinguishes pass, failure, timeout, crash, unsupported API and harness error. Run one known success and one intentional harness failure.
- [ ] P10.03 Run matching fixtures in a reference browser and this build at the same viewport, scale and fonts. Keep traces and images with browser versions.
- [ ] P10.04 Publish counts including skipped and unsupported cases per area. Keep Ekuma language conformance separate from browser compatibility.
- [ ] P10.05 Pin a local production React bundle and record its license. Render, update and unmount a counter using ordinary page APIs. Save the first missing API or divergent event without special-casing React.
- [ ] P10.06 Exercise one documentation page, blog, form and list application. Record final URL, revision or fixture digest, interaction attempted and first visible failure per case.
- [ ] P10.07 Reduce each confirmed compatibility issue to a fixture. Route parsing and layout failures to Blinkless, paint to Skialess, input to OwnFrame and bindings or policy here.

### 10.2 Make failures inspectable

- [ ] P10.08 Connect console errors, sanitized request timing and node selection to developer tools. Selecting a node highlights the corresponding painted bounds after scroll.
- [ ] P10.09 Ensure release builds have no debug listener by default. Test a clean launch with diagnostics disabled.
- [ ] P10.10 Check keyboard-only navigation, focus visibility and zoom on the address bar, links, form controls and tab strip. Inspect cropped or overlapping text at 200%.
- [ ] P10.11 Compare accessible name, role, state and focus against native assistive technology on each claimed host. Ensure password values never enter snapshots.
- [ ] P10.12 Verify composition input, selection and copy with multilingual text using an isolated clipboard test double. Record unsupported platform paths separately.

### 10.3 Gate

- [ ] P10.G Run `go test ./internal/compat -count=1 -v`. Attach the pinned manifest, raw denominators, reference comparisons, native accessibility observations and both repository results. A React failure limits the compatibility claim even when the smaller fixtures pass.

<a id="phase-11"></a>
## Phase 11: Decide what can ship

**Target** · Reproduce a declared preview scope on a clean machine. A restricted reader can be evaluated without claiming unrestricted browsing.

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

### 11.3 Gate

- [ ] P11.G Record `GOWORK=off make lint`, `GOWORK=off make test`, `GOWORK=off go test -race ./...`, release measurements and native smoke results on the candidate commit. State the supported audience and first open blocker before a release decision.

<a id="phase-12"></a>
## Phase 12: Add later capabilities on demonstrated demand

**Target** · Choose one workload at a time. These are separate future projects. None blocks the first static reader or trusted counter.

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

### 12.2 Gate

- [ ] P12.G For each selected API, record the motivating workload, threat review, focused command, consumer result, native artifact and both repository results. Leave the phase open while any selected item lacks evidence.

## Dependencies

| Work | Prerequisite | What can proceed independently |
|---|---|---|
| First window | Published modules resolve and render A | Draft fixture transport and navigation cases |
| Static reader | P01.G and request policy | Resource fixtures can use injected responses |
| Scripted text | P01.G and a trusted fixture source | No need to wait for remote font support |
| Event loop and live DOM | P04.G | Build event traces while auditing public node APIs |
| Todo app | P03.G, P05.G and P06.G | Model response failures with fixed bodies |
| Sessions | Navigation ownership and working origin keys | Storage tests can use a temporary profile |
| Remote scripts | P09.G for the target OS | Restricted demos and local compatibility work continue |
| Preview | P11.G for the declared scope | Publish only measured support, with open exclusions |
| Later APIs | Named consumer, relevant policy and test harness | Select by observed failures, independent of table order |

If work stops after one milestone, leave the next action beside its first unchecked prerequisite. Do not copy the checklist into a second progress file.

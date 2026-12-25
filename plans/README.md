# Own Browser / Desktop preview - Phase-wise implementation checklist

> **Parent:** [Own Browser](https://github.com/chinmay-sawant/own-browser) · Root implementation plan
>
> **Status:** Phases 1–8 and 11 (Linux preview candidate) pass on Linux under Xvfb; Phase 9 isolation/broker checks pass on Linux (independent security review and non-Linux hosts remain open); Phase 10 local compatibility harness passes (host reference-browser and native AT comparisons remain open). See [todo application results](07-todo-app.md#observations), [tabs and storage results](08-tabs-and-storage.md#observations), [isolation results](09-isolation.md#observations), [compatibility results](10-compatibility.md#observations) and [preview decision](11-release.md#observations).
>
> **Estimated effort:** One experienced Go developer working full time could spend 2–4 weeks on the static reader and another 4–8 weeks reaching trusted interactive examples. Re-estimate after phases 1 and 4. Allow several more months for site compatibility and isolation. No date for general browsing.

---

## Overview

The first useful result is a desktop window that opens a document, paints its text and styles, and follows a relative link. Build that before creating a JavaScript runtime. The second result is a button whose own script changes its painted label. The third is a small application that loads JSON, edits a list and stops pending requests when the user leaves.

Each numbered file owns its tasks and evidence. This index tracks the route through them. Each phase includes Go practices for the work at hand. [Version notes](versions.md) record what upstream published. [Fixtures](fixtures.md) give exact inputs, expected pictures, traces and measurement commands. Paths and checks in open phases describe proposed work.

The embedded examples pass [scripted text](04-ekuma.md#observations), [interaction](05-events.md#observations), [live DOM](06-live-dom.md#native-zoom-validation), the [local todo application](07-todo-app.md#observations), [tabs and storage](08-tabs-and-storage.md#observations) and [preview release measurements](11-release.md#observations). [Isolation](09-isolation.md#observations) and [compatibility](10-compatibility.md#observations) suites pass on Linux; [later web APIs](12-more-web-apis.md) remain demand-driven.

## Executive Summary

| Phase | First working result | Deciding observation |
|---|---|---|
| <a id="phase-1"></a>[01](01-first-window.md) | [**First window**](01-first-window.md) | A literal document renders with the proposed published modules |
| <a id="phase-2"></a>[02](02-navigation.md) | [**Static reader**](02-navigation.md) | Enter a URL, follow a relative link and return to the same scroll position |
| <a id="phase-3"></a>[03](03-resources.md) | [**Resources**](03-resources.md) | Delayed CSS and images appear in the right document |
| <a id="phase-4"></a>[04](04-ekuma.md) | [**Scripted text**](04-ekuma.md) | One trusted inline script changes actual pixels |
| <a id="phase-5"></a>[05](05-events.md) | [**Interaction**](05-events.md) | A native click runs page code exactly once |
| <a id="phase-6"></a>[06](06-live-dom.md) | [**Live DOM**](06-live-dom.md) | A page creates, moves and removes nodes without losing identity |
| <a id="phase-7"></a>[07](07-todo-app.md) | [**Application**](07-todo-app.md) | A local todo app loads JSON and submits a form |
| <a id="phase-8"></a>[08](08-tabs-and-storage.md) | [**Sessions**](08-tabs-and-storage.md) | Two tabs share only permitted state |
| <a id="phase-9"></a>[09](09-isolation.md) | [**Isolation**](09-isolation.md) | A hostile test page cannot reach host capabilities or hang the shell |
| <a id="phase-10"></a>[10](10-compatibility.md) | [**Compatibility**](10-compatibility.md) | Report exactly which web tests and application flows pass |
| <a id="phase-11"></a>[11](11-release.md) | [**Preview decision**](11-release.md) | Reproduce results from a clean checkout and state the supported trust level |
| <a id="phase-12"></a>[12](12-more-web-apis.md) | [**Later capabilities**](12-more-web-apis.md) | Add individual features only when a named workload needs them |

### How a click reaches the screen

```mermaid
sequenceDiagram
    participant Shell as Trusted shell
    participant Loop as Document loop
    participant JS as Ekuma
    participant DOM as Live document
    participant Paint as Blinkless and Skialess
    Shell->>Loop: Pointer up inside the content viewport
    Loop->>DOM: Find the target and event path
    Loop->>JS: Run the click listeners
    JS->>DOM: Change the counter text
    JS-->>Loop: Return after pending jobs
    Loop->>DOM: Read the latest document revision
    DOM->>Paint: Lay out changed content
    Paint-->>Shell: Present within the content viewport
```

At phase 4 the document only needs to handle a fixed target. At phase 6 it must preserve identity when nodes move. At phase 9 the renderer moves behind a process boundary. These are milestones for the same click.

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

### Using the examples

Each numbered file pairs a proposed Go implementation fragment with a visible result or failure case. The fragments omit package declarations and imports. Start with the smallest observation in the file and add the next behavior only after it passes. The source and tests in the repository are authoritative for implemented phases.

The [shared fixtures](fixtures.md) contain the full input pages. Use the [version snapshot](versions.md) to reproduce the initial dependency proposal. Record newer pins where the implementation actually selects them.

### Evidence rules

- `[ ]` means unstarted or unproven. `[x]` requires implementation and a passing check on the cited revision. `[~]` requires a reason, owner and next gate. A postponed feature stays open until that decision is recorded.
- Keep the row ID when editing. Append the commit, command, result and artifact link to the row or its phase gate. Record failures alongside the next action. A moved row gets one pointer to its new owner.
- For every phase with code, run `make lint` and `make test` from the repository root. Record both outcomes at the phase gate. Leave the gate open if either fails. Documentation-only edits require neither command.
- Use deterministic fixtures first. For visible behavior compare the expected result, the actual display operations and a directly inspected native frame. Record web preview and native results separately. An unreachable window stays unverified.
- Keep trusted fixtures separate from remote documents. Through phase 8, the script runner accepts only embedded test resources. External content stays script-free. Until phase 9, limit network smoke checks to selected test URLs in a disposable environment. Even without scripts, a remote file can exercise parsers and decoders. A successful fixture cannot authorize arbitrary web scripts.
- A gate covers its preceding rows and cited checks. Start with the first open prerequisite. Do not count dependency tags, example code or this plan as proof of working features.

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

## Follow-up checklists

- [Gaps still to close](13-gap-checklist.md)
- [Status of phases 01-12](14-earlier-plans-status.md)

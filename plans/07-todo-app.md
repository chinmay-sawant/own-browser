# Phase 07 · Run a todo app from local fixtures

[← 06-live-dom](06-live-dom.md) · [All phases](README.md) · [08-tabs-and-storage →](08-tabs-and-storage.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Passed on Linux under Xvfb; trusted interactive milestone complete. See [observations](#observations).
>
> **Estimated effort** 1–3 weeks, depending on parser interruption and module loading.

## Overview

Load a list containing **Read**, type **Write** and hit Enter. Remove Read. Make the next request fail. The remaining task must stay visible while **Retry** appears. Recover with one click, then navigate away during a slow reload.

## Executive Summary

**Target** · Complete [fixture F](fixtures.md#fixture-f) entirely from a trusted embedded origin. The [HTML processing model](https://html.spec.whatwg.org/multipage/webappapis.html) and [Fetch Standard](https://fetch.spec.whatwg.org/) define the reference behavior.

### Why this fixture is useful

The script appears before the form. If the parser runs the deferred script as soon as it sees its tag, `getElementById("add")` will return null. If `preventDefault` fails, Enter will navigate away. If a failed fetch clears the list, the data loss is visible without opening developer tools.

```js
document.getElementById("add").addEventListener("submit", event => {
  event.preventDefault();
  const data = new FormData(event.currentTarget);
  console.log("submitted", data.getAll("task"));
});
```

Use this listener in a separate form probe. Add two text inputs named `task` and one disabled input of that name. With values A, B and C, expect the submitted sequence A, B. Verify the original page URL is unchanged.

### Go practices for asynchronous results

Let a worker deliver immutable response data to the document owner. The pending operation table stays on that owner. Use a single completion function for success, abort and failure. Remove the record **before** entering a callback that can re-enter Go.

```go
type responseKey struct {
	document uint64
	request  uint64
}

type pending map[responseKey]func([]byte, error)

func (p pending) finish(key responseKey, body []byte, err error) bool {
	resolve, ok := p[key]
	if !ok {
		return false
	}
	delete(p, key)
	resolve(body, err)
	return true
}
```

Keep a response's HTTP status distinct from a transport error. The example limits itself to ownership and delivery. Production entries also need status, headers, cancellation and a body consumption flag. Once a worker hands off bytes it must never reuse their backing array.

| Response | Promise at fetch | Body read | Visible outcome in F |
|---|---|---|---|
| 200 with a JSON array | Resolves | Succeeds | New list |
| 500 with a JSON body | Resolves with `ok=false` | App skips it | Retry, existing list remains |
| 200 with malformed JSON | Resolves | Rejects | Retry, existing list remains |
| Aborted before response | Rejects once | Unavailable | No late success |

## Phase 7: Run a small application with external scripts and JSON

### 7.1 Load executable resources in order

- [x] P07.01 Resolve external classic scripts through the same policy and byte limits as other resources. A redirect out of the fixture origin must fail before evaluation.
- [x] P07.02 Implement parser-blocking classic scripts. A script placed between two elements must see the first element and be unable to find the second yet.
- [x] P07.03 Preserve order for deferred scripts despite reversed completion. Run a ready async script independently. Capture each trace relative to `DOMContentLoaded`.
- [x] P07.04 Preload a bounded ES module graph before entering Ekuma's synchronous module loader. Key by resolved URL and test duplicate imports, cycles and missing modules.
- [x] P07.05 Expose `window`, `document`, a minimal `navigator`, `location` and `history`. Assert `window === globalThis` and prevent the page from forging the displayed origin.
- [x] P07.06 Implement `URL` and `URLSearchParams` for the supported subset. Check repeated keys, spaces, percent encoding and resolution against the document base.
- [x] P07.07 Add same-origin `pushState`, `replaceState` and `popstate`. Verify the document survives traversal and a cross-origin state URL is rejected.

### 7.2 Bind networking and forms

- [x] P07.08 Build `fetch` around a VM promise and asynchronous request. Resolve on the owning loop and discard responses from a previous document.
- [x] P07.09 Expose response status, `ok`, filtered headers, `text()` and `json()`. Test a readable 404, invalid JSON and a second attempt to consume the same body.
- [x] P07.10 Wire cancellation to `AbortController`. Assert one rejection and transport cleanup on abort. Reject disallowed origins before a request leaves the fixture network.
- [x] P07.11 Implement asynchronous XHR through the same loader. Verify ready-state ordering, timeout, abort and network failure. Explicitly reject synchronous mode in this subset.
- [x] P07.12 Bind input value, checked state, selected options and disabled controls. Confirm the visible field, JS value and submitted data agree.
- [x] P07.13 Implement cancelable submit and `FormData` from successful controls. Check duplicate names, unchecked boxes, disabled fields and the active submitter.
- [x] P07.14 Encode GET queries and URL-encoded POST bodies. Verify Enter submission, cancellation and no duplicate delivery after re-render.

### 7.3 Separate parser, form and delivery bugs

- [x] P07.15 Delay the first deferred script until a later script finishes downloading. Record execution order and the point where the form becomes queryable.
- [x] P07.16 Exercise a resolver that calls `finish` again for its own key. Assert the second call returns false and the callback count remains one.
- [x] P07.17 Reject a second body read after successful JSON consumption. Confirm the transport sees no additional request.
- [x] P07.18 Submit two repeated names and a disabled control with the probe above. Check the order using `FormData.getAll`.

### 7.4 Evidence and exit

Keep one successful trace and one 500 → retry trace. Include the list text in DOM order, actual rendered rows, request count and whether the document generation changed.

- [x] P07.G Run `go test -race ./internal/... -run 'Test(Todo|ScriptOrder|Fetch|Form|HistoryState)' -count=1 -v`. Record F's exact request counts, rendered list, failure and retry behavior, and both repository results. This is the trusted interactive milestone.

## Observations

Local changes on `826bef4`, Go 1.27.5 (`linux/amd64`), Xvfb. `make lint`, `make test`, and `go test -race ./internal/... -run 'Test(Todo|ScriptOrder|Fetch|Form|HistoryState)' -count=1 -v` all passed.

`TestTodoLifecycle` ran [fixture F](fixtures.md#fixture-f) (`https://a.test/todo/` with `/todo/app.js` and `/api/items`) through the desktop OwnFrame host and captured each rendered state:

| Stage | Generation | Script reqs | `/api/items` reqs | Status | DOM rows | Painted rows | Frame |
|---|---:|---:|---:|---|---|---|---|
| Initial load | 1 | 1 | 1 | `Ready` | `["Read"]` | `["Read"]` | [Ready](evidence/07/ready.png) |
| Type `Write` + Enter | 1 | 1 | 1 | `Ready` | `["Read", "Write"]` | `["Read", "Write"]` | [Add](evidence/07/add.png) |
| Click `Read` | 1 | 1 | 1 | `Ready` | `["Write"]` | `["Write"]` | [Remove](evidence/07/remove.png) |
| Reload returns HTTP 500 | 1 | 1 | 2 | `Retry` | `["Write"]` | `["Write"]` | [Failure](evidence/07/failure.png) |
| Click Reload list again | 1 | 1 | 3 | `Ready` | `["Read"]` | `["Read"]` | [Recovered](evidence/07/recovered.png) |
| Slow reload started | 1 | 1 | 4 | `Loading` | `["Read"]` | `["Read"]` | [Slow](evidence/07/slow.png) |
| Navigate to `/d1` | 2 | 1 | 4 | — | — | — | In-flight request canceled; old runtime disposed |

Additional gate suites verified the isolated behaviors:

- `TestScriptOrderClassic`: parser-blocking `/todo/block` saw `#first` (`true`) and not `#add` (`false`); delayed `/todo/one` ran after `/todo/async` and before `/todo/two`, followed by `DOMContentLoaded`.
- `TestScriptOrderModules`: preloaded cyclic and duplicate imports (`a.js` ↔ `sub/b.js`) once each, logged `b` then `a`, and reported one diagnostic for the missing module without running it.
- `TestScriptOrderPolicy`: rejected a cross-origin redirect, an oversized (>2 MiB) script, and a `text/plain` script with 3 diagnostics while still executing the following inline script.
- `TestFetchResponse`, `TestFetchAbort`, `TestFetchSingleDelivery`, `TestFetchXHR`, and `TestFetchQueuedAfterNavigation`: verified status/headers filtering (no `Set-Cookie`), double-consume `TypeError` with no extra request (3 total calls), malformed JSON rejection, readable 404, cross-origin block, single `AbortError` with transport context cancellation, re-entrant `finishRequest` returning `false`, XHR sync refusal + readyState `1→2→3→4` + abort/timeout/error events, and disposal of queued responses after navigation.
- `TestFormControlSelection`, `TestFormCanceledAndSubmitter`, `TestFormDefaultNavigation`, and `TestHistoryStateTraversal`: verified `input`/`checkbox`/`radio`/`select` bindings, `FormData.getAll("task")` returning `A,B` while omitting disabled `C` and unchecked boxes, active submitter propagation, URL-encoded GET and POST submissions, `URL`/`URLSearchParams` encoding, and same-document `pushState`/`replaceState`/`popstate` with cross-origin rejection.

## Dependencies

[Resource order](03-resources.md), [event dispatch](05-events.md) and [stable DOM nodes](06-live-dom.md) must work before [fixture F](fixtures.md#fixture-f) can run unchanged.

[← 06-live-dom](06-live-dom.md) · [All phases](README.md) · [08-tabs-and-storage →](08-tabs-and-storage.md)

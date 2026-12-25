# Phase 08 · Keep two tabs independent

[← 07-todo-app](07-todo-app.md) · [All phases](README.md) · [09-isolation →](09-isolation.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Complete — verified with `-race` across `internal/policy`, `internal/session`, `internal/resource`, `internal/script`, and `internal/shell`.
>
> **Estimated effort** 1–2 weeks for basic tab ownership, then estimate durable profiles separately.

## Overview

Type a draft in tab A. Open the same page independently in tab B. Change the shared theme to blue. Both tabs may read the theme. Only A should contain the draft. Close A while a request is pending and watch for mistakes in B.

## Executive Summary

**Target** · Open two fixture origins in separate tabs. Use [fixture G](fixtures.md#fixture-g) to prove what survives a switch, a reload, a close and a restart.

### Decide where each piece of state belongs

| State | Owner or key | When it disappears |
|---|---|---|
| Caret, scroll, focus | Tab and history entry | Entry eviction or tab close |
| Pending script callback | Document generation and request | Completion, abort or document disposal |
| Session storage | Profile, top-level tab and origin | Tab close without restoration |
| Local storage | Profile and origin | Explicit clearing or ephemeral profile exit |
| HTTP cookie | Cookie jar with cookie and site rules | Expiry, applicable session end or clearing |

### Go practices for storage boundaries

Use distinct key types. This makes a call using a session key against a persistent map a compile-time error. Supply normalized, non-opaque origins from one URL policy implementation. Deny unsupported opaque origins until separate identity handling exists.

```go
type origin struct {
	scheme string
	host   string
	port   uint16
}

type persistentKey struct {
	profile uint64
	site    origin
}

type sessionKey struct {
	owner persistentKey
	tab   uint64
}
```

Two HTTPS URLs with omitted port and explicit 443 should yield equal origin keys. A different port must produce a different key. Cookie scoping follows its own rules. Do not reuse the storage key as the entire cookie policy.

### A restart that exposes partial writes

Create a temporary profile using `t.TempDir()`. Save blue and reopen it in a fresh store. Inject a write failure before the next snapshot replaces the old one. Close and reopen the store again. Blue must remain readable. Record the returned error and any orphaned temporary files. Run the same exercise with an ephemeral profile and inspect the temporary directory after shutdown.

## Phase 8: Manage tabs, sessions and browser controls

### 8.1 Keep tab state independent

- [x] P08.01 Move navigation, focus, pending work and VM ownership into a tab object. Give tabs stable IDs independent of display order.
- [x] P08.02 Switch between documents with different scroll positions and unsent input. Restore each position, caret and active control without replaying scripts.
- [x] P08.03 Cancel all tab work on close. Close the active tab during a fetch and prove the adjacent tab receives no callback.
- [x] P08.04 Throttle hidden tab animation work. A restored tab must repaint current state without replaying a hidden backlog.
- [x] P08.05 Wire new, close, next and previous tab commands. Verify focus stays in the address bar for a blank tab and shell controls remain keyboard accessible.
- [x] P08.06 Persist explicit bookmarks with safe display text. Confirm deleting a bookmark still removes it after restart. Exclude credentials from stored URLs.

### 8.2 Scope browser storage

- [x] P08.07 Define canonical origin and profile keys in `internal/policy`. Test default ports, distinct schemes and a different port on the same hostname.
- [x] P08.08 Add a session cookie jar with domain, path, expiry, Secure, HttpOnly and SameSite handling. Test server visibility separately from `document.cookie` visibility.
- [x] P08.09 Implement bounded `localStorage` per origin and profile. Verify the same origin in a second tab observes saved values and another origin cannot.
- [x] P08.10 Implement `sessionStorage` per origin and top-level tab. Test reload, an independently opened tab and final tab close.
- [x] P08.11 Handle quota exhaustion and failed disk writes without partially replacing previous state. Verify a clear-site-data action removes only the selected origin's records.
- [x] P08.12 Add a partitioned HTTP cache respecting freshness, `Vary`, validators and `no-store`. Confirm 304 reuse and separate authenticated representations.
- [x] P08.13 Verify an ephemeral profile leaves no history, cookie, cache or storage data in a clean temporary profile directory after exit.

### 8.3 Replay the close race

- [x] P08.14 Open tabs A, B and C. Close B, switch to C and deliver a result for B. Verify C keeps its own address and body.
- [x] P08.15 Use table cases for implicit HTTPS port, explicit 443 and 8443. Assert only the first two share local storage.
- [x] P08.16 Force a storage commit failure and restart the profile. Verify the previously committed value and observe the write error.
- [x] P08.17 Clear A while B holds another origin. Verify B retains its stored value and cache entry.

### 8.4 Evidence and exit

Attach the filled state matrix with separate server and script observations. Include a directory listing containing only relative test filenames, never a real user profile.

- [x] P08.G Run `go test -race ./internal/shell ./internal/session ./internal/resource -count=1 -v`. Attach G's observations across tabs and restarts, request counts for cache hits and misses, and both repository results.

## Observations

### Test runs (`-race`, `-count=1`)

- `go test -race ./internal/policy -run 'TestOrigin|TestKey' -count=1 -v` → **PASS** (`1.012s`)
- `go test -race ./internal/script -count=1` → **PASS** (`1.303s`)
- `go test -race ./internal/session -count=1 -v` → **PASS** (`1.043s`)
- `go test -race ./internal/resource -count=1 -v` → **PASS** (`4.424s`)
- `go test -race ./internal/shell -count=1 -v` → **PASS** (`11.495s`)

### Fixture G observed state matrix (`TestFixtureGStateAndIsolationMatrix`)

Seeded origin A (`https://a.test/book/`) in Tab 1 with `localStorage.theme=blue`, `sessionStorage.draft=one`, and server-set `Set-Cookie: sid=fixture; Path=/book/; Secure; HttpOnly; SameSite=Strict`.

| Observation | Persistent key (`localStorage.theme`) | Session key (`sessionStorage.draft`) | Server `Cookie` header | Script `document.cookie` |
|---|---|---|---|---|
| Tab 1 reloads A at `/book/` | `blue` | `one` | `present` (`sid=fixture`) | `""` (`sid` never exposed) |
| Tab 2 opens A at `/book/` | `blue` | `absent` | `present` (`sid=fixture`) | `""` (`sid` never exposed) |
| Tab 2 opens A at `/other/` | `blue` | `absent` | `absent` | `""` |
| Tab 2 opens B at `/book/` | `absent` | `absent` | `absent` | `""` |
| New ephemeral profile opens A | `absent` | `absent` | `absent` | `""` |
| Fresh tab after normal profile restart | `blue` | `absent` | `absent` (session cookie not persisted) | `""` |

### Relative temporary profile directory listings

- Durable test profile directory after restart: `cookies.json`, `storage.json` (zero `.tmp-*` orphaned files).
- Durable test profile directory after injected write failure (`TestStorageCommitFailureRecoveryAndQuota`): `storage.json` only (zero `.tmp-*` orphaned files; returned injected error and preserved previously committed `"blue"` across reopen).
- Ephemeral test profile directory after close (`TestEphemeralProfileLeavesZeroFiles`, `TestFixtureGStateAndIsolationMatrix`): `0` files.

### Partitioned HTTP cache request counts (`TestHTTPCache*`)

- `TestHTTPCacheFreshnessAnd304Revalidation`: 4 client fetches → `misses=1`, `hits=2`, `revalidations=1` (HTTP 304 body reused), `stores=1`, `server_requests=2`.
- `TestHTTPCacheVaryNoStoreAndAuthPartition`: `Vary: Accept-Language` served cached `en-US` without a 3rd server hit (`hits=2` for 3 fetches); `Cache-Control: no-store` bypassed cache on every fetch (`hits=4`); `Authorization` headers partitioned Alice and Bob cleanly (`hits=6` across 3 auth fetches with 1 cache hit).
- `TestHTTPCacheOriginPartitionAndScopedClear`: clearing origin A forced a miss for A (`hitsA: 1 → 2`) while origin B remained a cache hit (`hitsB: 1`).

## Dependencies

Use [navigation](02-navigation.md) for history, [the application fixture](07-todo-app.md) for pending work and [the state matrix](fixtures.md#fixture-g) for expected sharing.

[← 07-todo-app](07-todo-app.md) · [All phases](README.md) · [09-isolation →](09-isolation.md)

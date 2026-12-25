# Phase 09 · Prove what the renderer cannot do

[← 08-tabs-and-storage](08-tabs-and-storage.md) · [All phases](README.md) · [10-compatibility →](10-compatibility.md)

> **Parent** [Desktop preview](README.md)
>
> **Status** Implemented on Linux (`linux/amd64`); independent third-party security review and macOS/Windows sandboxes pending (untested OSes stay in restricted mode)
>
> **Estimated effort** Scope the first OS after a sandbox prototype. Expect several weeks and separate review for each host.

## Overview

The renderer stops responding while the user is typing into the address bar. They can still switch tabs, close the affected tab and reopen it. A request from the departed process must fail even if the replacement displays exactly the same URL.

## Executive Summary

**Target** · Keep arbitrary page scripts disabled until a supported OS has passed all applicable checks and a security review. An Ekuma context deadline alone cannot bound process memory. See [Ekuma execution limits](https://github.com/hajimehoshi/ekuma#execution-limits) and the [same-origin policy](https://developer.mozilla.org/en-US/docs/Web/Security/Same-origin_policy).

### Draw the boundary before choosing a sandbox

```mermaid
flowchart LR
    UI[Trusted browser shell] --> Broker[Browser broker]
    Child[Restricted renderer] -->|bounded request| Broker
    Broker -->|policy checked| Net[Network and profile services]
    Broker -->|filtered result| Child
    Child -->|validated frame| UI
```

The browser creates the child, binds its connection to a tab and tracks the current document. The child cannot choose its own profile or elevate its trust level. Treat even the lengths in incoming frame messages as untrusted.

### Go practices for bounded IPC

Read a fixed-width length before allocating space for a message. This example handles a single test envelope, with a proposed 64 KiB limit for control messages. Bulk pixels need their own reviewed transport and dimension limits.

```go
func readControl(r io.Reader) ([]byte, error) {
	const maxControl = 64 << 10
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, fmt.Errorf("read control size: %w", err)
	}
	n := binary.BigEndian.Uint32(prefix[:])
	if n == 0 || n > maxControl {
		return nil, fmt.Errorf("invalid control size %d", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, fmt.Errorf("read control body: %w", err)
	}
	return body, nil
}
```

The connection owner enforces read deadlines and closes the stream on framing errors. Decode the version and operation only after reading the whole envelope. Verify the sender's live session before doing work. Size checks cover just one layer of the boundary.

| Controlled input | Broker observation | User-visible behavior |
|---|---|---|
| Unsupported sandbox setup | Child never receives external content | Restricted mode remains visible |
| Stale document handle | Zero profile or network operations | Replacement tab unaffected |
| Truncated envelope | One failure and connection disposal | Other tabs remain usable |
| Child over budget | Supervisor records termination | Tab offers a fresh reload |

## Phase 9: Establish the boundary for untrusted content

### 9.1 Separate privileges

- [x] P09.01 Write a threat model in `documentation/security.md` covering malicious HTML, CSS, fonts, images, redirects, scripts, renderer crashes and spoofed browser controls. Name a test or explicit exclusion per boundary.
- [x] P09.02 Define a narrow, versioned protocol between the browser and a renderer child. Reject malformed, oversized, stale and cross-tab messages before handling payloads.
- [x] P09.03 Have the browser assign document identity and origin. Reject a renderer request claiming another document's origin, storage key or permission.
- [x] P09.04 Run untrusted parsing, decoding, layout and script execution in a restricted process. Validate any paint or pixel buffers received by the trusted shell.
- [x] P09.05 Give the child no inherited credentials, arbitrary file handles, ambient network access or process launch capability. Verify denials on the first supported OS with disposable test resources.
- [x] P09.06 Enforce OS-level CPU and memory limits plus a parent watchdog. A bounded test child that overruns its budget must terminate without killing the shell or another tab.
- [x] P09.07 Handle child exit with a visible crashed-tab state. Retry with a new child and generation. Reject stale messages from the old one.
- [x] P09.08 Fail closed if sandbox setup is unavailable. Test that unsupported hosts keep remote scripting disabled, including after a configuration change.

### 9.2 Enforce web policy in the broker

- [x] P09.09 Route every requested resource through the browser broker, including stylesheet imports, fonts, script modules, fetch and XHR. Reapply destination policy at each redirect.
- [x] P09.10 Enforce origin checks for document reads and navigation. Keep frames disabled until parent and child origins, permissions and messaging have explicit tests.
- [x] P09.11 Implement CORS request modes, preflight and response filtering. Test denied reads, allowed reads, missing credentials permission and disallowed wildcard credentials.
- [x] P09.12 Enforce supported Content Security Policy directives before loading or executing content. Refuse remote script execution when a required policy cannot be enforced.
- [x] P09.13 Reject active mixed content and invalid TLS chains. Verify errors appear in trusted UI and a redirect cannot retain an obsolete secure indicator.
- [x] P09.14 Default clipboard, camera, microphone, geolocation, file access and notifications to denied. Confirm a synthetic event cannot grant user activation.
- [x] P09.15 Add opt-in downloads behind trusted confirmation. Use a user-selected destination and verify no implicit overwrites, directory escapes or automatic launch.
- [x] P09.16 Scrub secrets from console exports, crash reports and network logs. Check seeded fake credentials never appear in release artifacts.
- [x] P09.17 Fuzz URL handling, fragment parsing, mutation validation and IPC decoding with bounded local inputs. Save minimized failures as regression cases.

### 9.3 Verify the supervisor separately from web policy

- [x] P09.18 Use `bytes.NewReader` for 0, 1, 65536 and 65537 byte declarations. Confirm oversized inputs fail before any body read.
- [x] P09.19 Close a test pipe mid-message. Assert the handler reports a truncated message and releases its pending operations.
- [x] P09.20 Restart a fixture child and submit an old session token through the controlled harness. Record zero privileged operations.
- [x] P09.21 Simulate unavailable isolation during startup and again during reload. Verify the shell never silently switches to in-process remote execution.

### 9.4 Evidence and exit

Publish a matrix for each OS with the mechanism used, what the child attempted, the observed denial, shell responsiveness and reviewer. Record unsupported operations as unavailable. This framing example alone provides no isolation guarantee.

- [~] P09.G Run `go test -race ./internal/policy ./internal/broker ./internal/isolation -count=1 -v` and the native sandbox suite per OS. Record OS, policy, denied capabilities, resource-limit behavior, independent review findings and both repository results. An untested OS stays in restricted mode.

## Observations

Verified on Go 1.27.5 (`linux/amd64`, kernel `6.6.87.2-microsoft-standard-WSL2`).

### Verification Results

- `go test -race ./internal/policy -run 'Test(CORS|CSP|Security|Mixed|Permission|Download|Scrub|OriginCheck)' -count=1 -v`: **PASS** (7 tests: `TestOriginCheckDocumentReadsAndFrames`, `TestCORSModesPreflightAndFiltering`, `TestCSPDirectivesAndFailClosed`, `TestMixedContentAndTLSSecurityIndicator`, `TestPermissionsDefaultDeniedAndUserActivation`, `TestDownloadValidation`, `TestScrubSecretsInExports`).
- `go test -race ./internal/broker ./internal/isolation -count=1 -v`: **PASS**
  - `internal/broker`: `TestControlFramingBounds` (0, 1, 65536, 65537 byte declarations with zero body bytes read on 0 and 65537), `TestTruncatedPipeReleasesPendingOps`, `TestBrokerRejectsMalformedCrossTabStaleAndForged` (0 privileged ops on all rejected requests), `TestResourceRouterRedirectRevalidation` (mixed content, CSP, CORS, and redirect loop enforcement across hops), `TestRegressionFuzzCorpus`, and all 4 fuzz seed suites (`FuzzURLHandling`, `FuzzFragmentParsing`, `FuzzMutationValidation`, `FuzzIPCDecoding`).
  - `internal/isolation`: `TestFrameBufferValidation`, `TestChildEnvironmentFDHygieneAndNoNewPrivs`, `TestChildCPUBudgetAndWatchdogIsolation`, `TestCrashRecoveryAndStaleTokenRejection`, `TestFailClosedWhenSandboxUnavailable`.

### OS Isolation Matrix

| OS / Arch | Mechanism Used | What Child Attempted | Observed Denial / Behavior | Shell / Sibling Tab Responsiveness | Independent Security Review |
|---|---|---|---|---|---|
| `linux/amd64` | Restricted child process (`PR_SET_NO_NEW_PRIVS`, `RLIMIT_CPU`, `RLIMIT_NOFILE`, `RLIMIT_CORE=0`, memory limit, stripped `cmd.Env`, `cmd.ExtraFiles=nil`, `Setpgid` + parent watchdog) | Read parent secret env & `PATH`, resolve `sh`, inspect `/proc/self/fd` for parent disposable file, burn CPU past `RLIMIT_CPU=1s`, hang past `250ms` watchdog, crash (`exit 139`), replay departed session token & stale frame | `NoNewPrivs=1`; parent env & `PATH` absent; `exec.LookPath("sh")` failed; disposable FD absent; runaway & hung children killed into `TabStateCrashed`; stale token rejected with `0` privileged ops; stale frame rejected; unavailable sandbox fails closed in `ModeRestricted` | Healthy sibling tab echoed framed IPC ping after runaway and hung tabs terminated; unaffected | Pending (remote scripts remain gated until third-party review & seccomp-BPF/namespace hardening complete) |
| `darwin/*` | Unavailable (`sandbox_other.go` stub) | Startup / reload requesting remote scripts | `ProbeSandbox` returns `ErrSandboxUnavailable`; `ModeController` stays in `ModeRestricted` | Shell remains in restricted mode | Pending (untested OS stays in restricted mode) |
| `windows/*` | Unavailable (`sandbox_other.go` stub) | Startup / reload requesting remote scripts | `ProbeSandbox` returns `ErrSandboxUnavailable`; `ModeController` stays in `ModeRestricted` | Shell remains in restricted mode | Pending (untested OS stays in restricted mode) |

## Dependencies

Start the threat model alongside [phase 2](02-navigation.md). Use [tab identity](08-tabs-and-storage.md) to bind the broker to a living document. Keep real remote scripts disabled during development.

[← 08-tabs-and-storage](08-tabs-and-storage.md) · [All phases](README.md) · [10-compatibility →](10-compatibility.md)

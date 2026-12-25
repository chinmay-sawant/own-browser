# Own Browser Security & Threat Model

This document defines the privilege boundary between the trusted browser process (UI shell + broker + profile/network services) and untrusted renderer child processes, and maps each threat surface to either an automated verification test or an explicit exclusion.

## Trust Architecture

```mermaid
flowchart LR
    UI[Trusted browser shell] --> Broker[Browser broker]
    Child[Restricted renderer child] -->|length-prefixed control IPC <= 64 KiB| Broker
    Broker -->|CSP, CORS, mixed-content, TLS, origin checks| Net[Network & profile services]
    Broker -->|filtered result| Child
    Child -->|validated RGBA8 frame| UI
```

Core invariants:

1. **Browser-owned identity**: The broker assigns `TabID`, `DocumentID`, monotonic `Generation`, cryptographic `SessionToken`, and canonical `OriginURL`. A renderer cannot select its own profile, storage namespace, origin, or permission state.
2. **Fail-closed execution**: Arbitrary remote script execution stays disabled (`ModeRestricted`) whenever OS sandbox setup is unavailable at startup, after a configuration change, or during a tab reload. Unsupported operating systems remain in restricted mode.
3. **Bounded IPC framing**: Every control message uses a 4-byte big-endian length prefix validated to `1..65536` bytes (`MaxControlSize`) before any body allocation or read. Truncated streams immediately cancel pending operations and dispose the connection.

## Threat Matrix & Verification Boundaries

| Threat Surface | Attack Vector | Mitigation / Boundary | Verification Test or Explicit Exclusion |
|---|---|---|---|
| **Malicious HTML** | Deeply nested/malformed fragments, NUL bytes, inline event handler injection (`onclick`, `srcdoc`), oversized DOM mutation payloads | Strict mutation validation (`ValidateDOMMutation`), bounded attribute/value lengths, fragment sanitization (`ParseFragment`), child-process isolation | `internal/broker`: `TestRegressionFuzzCorpus`, `FuzzFragmentParsing`, `FuzzMutationValidation` |
| **Malicious CSS** | Stylesheet `@import` redirecting to HTTP active mixed content or disallowed cross-origin hosts | All stylesheet loads route through `ResourceRouter`; mixed-content (`CheckMixedContent`) and CSP (`style-src`) reapplied at every redirect hop | `internal/broker`: `TestResourceRouterRedirectRevalidation`; `internal/policy`: `TestCSPDirectivesAndFailClosed`, `TestMixedContentAndTLSSecurityIndicator` |
| **Malicious Fonts** | Cross-origin font exfiltration or redirect to insecure/disallowed origin | Font loads route through `ResourceRouter` with CORS (`CORSModeCORS`), `font-src` CSP, and mixed-content enforcement at each hop | `internal/broker`: `TestResourceRouterRedirectRevalidation` |
| **Malicious Images & Paint Buffers** | Decompression/dimension bombs, integer overflow in `width * 4 * height`, truncated pixel buffers, stale frames from a departed child | Trusted shell validates `FrameBuffer` (`ValidateFrameBuffer`: tab ID, generation, format `RGBA8`, `<= 8192x8192`, `<= 64 MiB`, exact `stride * height == len(Pixels)`) before blitting | `internal/isolation`: `TestFrameBufferValidation`, `TestCrashRecoveryAndStaleTokenRejection` |
| **Redirects** | HTTPS-to-HTTP downgrade retaining obsolete secure indicator, redirect loops, cross-origin CORS/CSP bypass on redirect hop, invalid TLS chain | `ResourceRouter` caps hops at `MaxRedirects = 10` and re-evaluates TLS, mixed content, CSP, and CORS on every hop; `EvaluateNavigationSecurity` downgrades HTTPS→HTTP to `IndicatorInsecure` and fails invalid TLS with `IndicatorError` | `internal/policy`: `TestMixedContentAndTLSSecurityIndicator`; `internal/broker`: `TestResourceRouterRedirectRevalidation` |
| **Scripts (Remote & Untrusted)** | Infinite CPU loops, memory exhaustion, CSP bypass, forged origin/storage/permission IPC messages, cross-tab access | Restricted child process (`PR_SET_NO_NEW_PRIVS`, `RLIMIT_CPU`, `RLIMIT_NOFILE`, `RLIMIT_CORE=0`, memory ceiling, parent watchdog), fail-closed CSP (`AllowRemoteScript`), broker session/origin/storage validation | `internal/isolation`: `TestChildCPUBudgetAndWatchdogIsolation`, `TestFailClosedWhenSandboxUnavailable`; `internal/broker`: `TestBrokerRejectsMalformedCrossTabStaleAndForged`; `internal/policy`: `TestCSPDirectivesAndFailClosed`, `TestCORSModesPreflightAndFiltering` |
| **Renderer Crashes & Pipe Truncation** | Child segfault/OOM/SIGXCPU, pipe closed mid-message leaving leaked work, replay of old session token after tab reload on the same URL | Supervisor transitions affected tab to `TabStateCrashed`, revokes departed session token, respawns with `Generation + 1`, and leaves sibling tabs responsive; truncated frames cancel and release all pending broker ops | `internal/isolation`: `TestCrashRecoveryAndStaleTokenRejection`, `TestChildCPUBudgetAndWatchdogIsolation`; `internal/broker`: `TestTruncatedPipeReleasesPendingOps`, `TestControlFramingBounds` |
| **Spoofed Browser Controls** | Synthetic DOM events claiming user activation, unconfirmed downloads, path traversal/overwrites/auto-launch in downloads, unauthorized permission grants | `UserActivationState` rejects `IsTrusted == false`; all sensitive permissions (`clipboard`, `camera`, `microphone`, `geolocation`, `file-access`, `notifications`) default to denied; `ValidateDownload` requires explicit user confirmation, absolute user-selected directory, no path escape, no overwrite, and `AutoLaunch == false` | `internal/policy`: `TestPermissionsDefaultDeniedAndUserActivation`, `TestDownloadValidation` |
| **Credential & Secret Leakage** | Parent environment secrets or open FDs inherited by child; bearer tokens, cookies, URL userinfo, or API keys written into console exports, crash reports, or network logs | Child launches with stripped `cmd.Env` and `cmd.ExtraFiles = nil`; `ScrubSecrets` / `ScrubHeaders` / `ScrubExport` redact credentials from all exports | `internal/isolation`: `TestChildEnvironmentFDHygieneAndNoNewPrivs`; `internal/policy`: `TestScrubSecretsInExports` |

## Explicit Exclusions & Current Limitations

1. **Subframes / `<iframe>` (`P09.10`)**: Disabled by default (`FramePolicy{FramesEnabled: false}`). Frames remain excluded until parent/child origin isolation, cross-frame permissions, and `postMessage` boundaries have dedicated automated tests. Verified by `TestOriginCheckDocumentReadsAndFrames`.
2. **Non-Linux Host OSes (`P09.08`, `P09.G`)**: macOS (`Seatbelt` / App Sandbox) and Windows (`AppContainer` / Job Objects) sandboxes are not yet implemented. `ProbeSandbox` returns `ErrSandboxUnavailable` on non-Linux hosts so they remain in `ModeRestricted`.
3. **Linux Kernel Namespace / Seccomp-BPF Hardening**: Current Linux isolation enforces `PR_SET_NO_NEW_PRIVS`, `RLIMIT_CPU`, `RLIMIT_NOFILE`, `RLIMIT_CORE=0`, memory limits, stripped environment, zero inherited extra FDs, and parent process-group watchdog termination. Full seccomp-BPF syscall filtering and network/mount namespaces (`CLONE_NEWNET` / `CLONE_NEWUSER`) are tracked for host-specific hardening before enabling arbitrary untrusted remote scripts in release builds.
4. **Independent Third-Party Security Review (`P09.G`)**: Required before removing the restricted-mode gate for arbitrary remote scripts on any OS. Until completed, remote script execution remains gated behind explicit local/test configuration.

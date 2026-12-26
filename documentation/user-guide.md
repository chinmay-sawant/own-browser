# Own Browser user guide

Own Browser is a Go desktop reader for static HTML with an allowlisted offline interactive demo. It targets Linux X11/OpenGL desktops and keeps remote network documents script-free by default.

## Installation and standalone build

### Prerequisites

- Go 1.27.5 or newer
- A graphical Linux desktop with X11 and OpenGL
- A C compiler, `pkg-config`, and development headers for X11, OpenGL, and ALSA

On Debian or Ubuntu, install the required system libraries with:

```sh
sudo apt-get install build-essential pkg-config \
  libx11-dev libxrandr-dev libxcursor-dev libxi-dev \
  libxinerama-dev libxxf86vm-dev libgl1-mesa-dev libasound2-dev
```

For headless Linux test runs, also install `xvfb` and `xauth`.

### Build and run

Build a standalone stripped binary without using a Go workspace file:

```sh
GOWORK=off go build -trimpath -ldflags="-s -w" -o own-browser ./cmd/own-browser
```

Run the compiled binary from any directory:

```sh
./own-browser
```

The binary embeds the offline start page and demo fixtures, so it needs neither the source checkout nor a network connection after compilation.

### Startup flags

| Flag | Default | Purpose |
|---|---|---|
| `-dev` | `false` | Open the developer tools dock at startup |
| `-perf` | `true` | Sample frame timings for the DevTools Frame tab |
| `-addr` | `127.0.0.1:8145` | Local `pprof` debug listener address, started only when both `-dev` and `-perf` are enabled |
| `-fps` | `0` | Desktop present cap (`60`, `120`, `144`, `240`, or `0`/`-1` for uncapped) |
| `-window-control` | `true` | Draw custom minimize, maximize, and close controls in the titlebar |

Release launches without `-dev` open no debug HTTP listener.

## Keyboard controls and tabs

| Action | Shortcut |
|---|---|
| Focus and select the address bar | `Ctrl+L` |
| Open a new blank tab | `Ctrl+T` |
| Close the active tab | `Ctrl+W` |
| Switch to the next tab | `Ctrl+Tab` or `Ctrl+PageDown` |
| Switch to the previous tab | `Ctrl+Shift+Tab` or `Ctrl+PageUp` |
| Back / Forward in tab history | `Alt+Left` / `Alt+Right` |
| Open the bundled start page | `Alt+Home` |
| Reload the current page | `Ctrl+R` or `F5` |
| Stop a pending navigation | `Esc` |
| Submit address or activate focused link | `Enter` |
| Move focus between address bar and links | `Tab` / `Shift+Tab` |
| Copy, paste, or select all in the address bar | `Ctrl+C`, `Ctrl+V`, `Ctrl+A` |
| Scroll the page | Mouse wheel, arrow keys, `Page Up`/`Page Down`, `Home`, `End` |

When you close the last tab, Own Browser opens a fresh blank tab and focuses the address bar. Switching tabs saves and restores each tab's scroll position, focus, and unsent form values without re-running scripts.

### Zoom

The desktop window follows the host display DPI scale through OwnFrame and Ebiten. Layout readability at 200% effective CSS viewport zoom is verified in automated compatibility tests (`internal/compat`), while per-tab `Ctrl++`/`Ctrl+-` keyboard zoom shortcuts are not yet wired in the desktop window host.

## Profile location and data removal

Own Browser supports two profile modes in `internal/session`:

- **Ephemeral mode (default in the desktop window)**: `cmd/own-browser` starts with `session.ProfileConfig{ID: 1, Ephemeral: true}`. Cookies, `localStorage`, `sessionStorage`, and bookmarks live strictly in memory with zero disk footprint. Closing the window wipes all state.
- **Bookmarks bar**: the browser ships no bookmarks. At start the desktop window reads `own-browser/bookmarks.json` from the user config directory (`~/.config` on Linux, `%AppData%` on Windows), as `{"items":[{"id":"bm-1","title":"Example","url":"https://example.com/"}]}`. It never writes that file.
- **Durable profile directory**: When opened with `Ephemeral: false` and an explicit directory path (such as a temporary or user-designated profile folder), the profile writes three JSON files atomically inside that directory:
  - `storage.json`: per-origin `localStorage` entries (default 1 MiB quota per origin)
  - `cookies.json`: persistent non-expired cookies (session cookies are never written to disk)
  - `bookmarks.json`: user bookmarks with sanitized titles and URL credentials stripped

### Removing profile data and clearing site data

- **Ephemeral desktop session**: Close the window. No files are written to disk. Closing an individual tab also discards that tab's `sessionStorage`.
- **Durable profile directory**: Close the browser and delete the profile directory, or delete `storage.json`, `cookies.json`, and `bookmarks.json` inside it.
- **Single-origin cleanup**: `Profile.ClearSiteData(origin, clearCache)` removes `localStorage`, `sessionStorage`, cookies, and HTTP cache entries for the selected origin without touching other origins.

## Script trust policy

Own Browser enforces a fail-closed script policy:

1. **Allowlisted embedded fixtures only**: JavaScript executes via Ekuma (`v0.6.1`) only for embedded demo documents loaded through `fixture.go`:
   - `https://a.test/todo/` (with `/todo/app.js` and `/api/items`)
   - `https://a.test/d1`
   - `https://a.test/d2`
   - `https://a.test/e`
   - `https://a.test/events`
2. **Static embedded pages**: `https://a.test/book/index.html`, `https://a.test/book/next.html`, and `https://a.test/notes/index.html` load without a script capability.
3. **Remote network documents stay script-free**: Pages fetched over HTTP or HTTPS, and any redirect target, never receive a script capability and never allocate an Ekuma VM. A link inside a remote page cannot invoke the embedded fixture loader.
4. **Network guardrails**: Network loads use direct HTTP(S) connections, reject private and reserved IP addresses, and block HTTPS-to-HTTP downgrades. Limits are 8 MiB per document, 64 KiB for response headers, 30 seconds per request, and at most 10 redirects.
5. **Fail-closed Phase 9 gate**: Arbitrary remote script execution remains disabled (`ModeRestricted`) until an independent third-party security review (`P09.G`) and per-OS sandbox sign-off are complete. See [documentation/security.md](security.md) for the full threat model and verification matrix.

## Supported and unsupported web APIs

### Supported

- **Static document rendering**: HTML5 parsing, inline and external CSS stylesheets, images, and validated WOFF2 `@font-face` fonts (up to 2 MiB per font)
- **DOM and events (in allowlisted scripted pages)**: `createElement`, `createTextNode`, `appendChild`, `insertBefore`, `removeChild`, `textContent`, `setAttribute`, `getAttribute`, `removeAttribute`, `classList`, `querySelector`, `querySelectorAll`, capture/target/bubble event dispatch, `stopPropagation`, delegated click events, and form input/submit handling
- **Timers and utilities**: `setTimeout`, `clearTimeout`, `setInterval`, `clearInterval`, `requestAnimationFrame`, `cancelAnimationFrame`, `console`, `URL`, `URLSearchParams`, `fetch()` (JSON responses and `AbortController`)
- **Session storage**: origin-scoped `localStorage`, tab-scoped `sessionStorage`, and `document.cookie`

### Unsupported

Observed in Phase 10 compatibility checks (`plans/10-compatibility.md`) and Phase 9 security exclusions (`documentation/security.md`):

- `Element.prototype.attachShadow` (Shadow DOM)
- `document.createComment` (blocks unmodified React 18 DOM bundles; minimal reproduction in `testdata/wpt/fixtures/repro-create-comment.html`)
- Synchronous `XMLHttpRequest`
- Subframes (`<iframe>`, disabled by default under `FramePolicy{FramesEnabled: false}`)
- WebRTC, WebGL, Service Workers, Web Workers, CacheStorage, IndexedDB, and `SharedArrayBuffer` / COOP / COEP
- Remote non-WOFF2 `@font-face` formats (TTF, OTF, and WOFF1 fall back to host system fonts)

## Known defects and limitations

- **Linux desktop target only**: Native windowing and isolation are tested on Linux X11/OpenGL. macOS (`Seatbelt` / App Sandbox) and Windows (`AppContainer` / Job Objects) sandboxes are not implemented; `ProbeSandbox` returns `ErrSandboxUnavailable` on non-Linux hosts so they stay in `ModeRestricted`.
- **Incomplete Linux kernel hardening**: Linux renderer isolation currently enforces `PR_SET_NO_NEW_PRIVS`, `RLIMIT_CPU`, `RLIMIT_NOFILE`, `RLIMIT_CORE=0`, memory caps, stripped environment variables, zero inherited extra file descriptors, and parent watchdog termination. Full seccomp-BPF syscall filtering and user/network/mount namespaces (`CLONE_NEWNET` / `CLONE_NEWUSER`) remain open.
- **Framework compatibility**: While a local minimal React-compatible counter runs on ordinary DOM APIs, unmodified React 18 bundles fail on missing `document.createComment`.
- **Reference-browser reftests open**: Side-by-side Chromium/Firefox trace and screenshot comparisons (`P10.03`) have not yet been captured on a host with a reference browser installed.
- **Native assistive technology and IME open**: Accessibility tree snapshots and password redaction are verified in headless Linux tests, but live verification against AT-SPI/Orca, VoiceOver, and NVDA (`P10.11`) is still open. Headless Linux runs also lack native IBus/Fcitx IME preedit windows (`P10.12`).
- **Ephemeral-only CLI launch**: The desktop executable does not yet expose a CLI flag to attach a durable on-disk profile directory.

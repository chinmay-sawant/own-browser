# Own Browser

Own Browser is a Go desktop reader for static HTML. It starts with three offline pages. Follow **Read chapter two**, open **Notes**, then go Back to return to your place. Press Ctrl+L, enter a complete address such as `https://example.com/` and press Enter to load a public page.

![Desktop reader with its own navigation bar](plans/evidence/02/home.png)

## Run the reader

Use Go 1.27.5 or a compatible newer toolchain and a graphical desktop. The first build needs the modules in [go.mod](go.mod). After compilation the bundled demo needs neither the checkout nor a network connection.

```sh
make run
```

The equivalent Go command is `GOWORK=off go run ./cmd/own-browser`. Close the window or press Ctrl+C in the terminal to quit. For a standalone Linux binary, run `GOWORK=off go build -o /tmp/own-browser ./cmd/own-browser`.

Choose **Interactive** to try the embedded scripted text, counter, live DOM and timer examples, or **Tasks** to try the embedded todo app (`https://a.test/todo/`). Run `go run ./cmd/own-browser -dev` to inspect desktop frame timings.

## Controls

| Action | Keyboard |
|---|---|
| Focus and select the address | **Ctrl+L** |
| Copy a selected address or paste | Ctrl+C or Ctrl+V |
| Open an address or activate a focused link | Enter |
| Move between the address and links | Tab or Shift+Tab |
| Back or Forward | Alt+Left or Alt+Right |
| Reload or stop the pending request | Ctrl+R or F5, Esc to stop |
| Open the bundled start page | Alt+Home |
| Scroll | Wheel, arrows, Page Up/Down, Home or End |

The toolbar shows the current origin separately while you edit. The Reload button becomes Stop during a request. A failed navigation keeps the existing page in view.

## What the reader loads

Use only trusted test pages in a disposable environment. The renderer runs in the application process without a sandbox. Only allowlisted embedded examples run JavaScript. Network documents and redirects stay script-free. The reader supports static HTML with inline CSS and prefers a light color scheme. Static pages support external stylesheets, images and WOFF2 fonts. See the [roadmap](plans/README.md).

The address bar uses `https://a.test/start` for the bundled demo. A link in a remote document cannot select the embedded loader. Network requests use direct HTTP(S) connections, reject private and reserved destinations and block HTTPS downgrades. The document limit is 8 MiB, the header limit is 64 KiB, and a request gets 30 seconds and at most ten redirects.

## Check a change

```sh
make lint
make test
```

The Linux build needs a C compiler, pkg-config and the development headers for X11, OpenGL and ALSA. On Debian or Ubuntu, a starting set is `build-essential pkg-config libx11-dev libxrandr-dev libxcursor-dev libxi-dev libxinerama-dev libxxf86vm-dev libgl1-mesa-dev libasound2-dev`.

For headless Linux, install `xvfb` and `xauth`. The test target runs under Xvfb automatically when `DISPLAY` is unset. To force a virtual display on a desktop, use `xvfb-run -a make test`. The tests inspect the renderer's display list. For native window captures and navigation traces see [phase 2](plans/02-navigation.md#observations).

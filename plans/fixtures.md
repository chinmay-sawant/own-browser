# Own Browser / Reference - Fixture inputs and observable results

[Return to the implementation checklist](README.md)

The [embedded start page](../testdata/site/index.html) implements A. See the [phase 1 evidence](01-first-window.md#observations). The [second chapter](../testdata/site/chapter.html) adds a fixed banner and a return link to B for native checks. The [notes page](../testdata/site/notes.html) links back to the first page. The slower responses and failures in B use injected test inputs. C through G remain proposed inputs. Use the same fixture bytes in headless and native runs. Capture the actual display and native window separately. Label expected and observed results distinctly.

Serve `https://a.test` and `https://b.test` through an injected in-memory transport. Keep normal networking disabled in that harness. The transport must recognize an explicit fixture capability from the test host. A hostname printed in user-provided HTML grants no privileges.

<a id="fixture-a"></a>
## A. Literal document and first window

Path `testdata/site/index.html`. Use a 960 × 640 viewport, scale 1, and a fixed font in the harness. The heading must appear above the paragraph inside the blue card. The literal braces catch accidental Go template execution. The final link should be below the initial viewport.

```html
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Reader</title>
  <style>
    body { font-family: sans-serif; margin: 24px; color: #17283b; background: white; }
    .card { padding: 16px; background: #dcecff; }
    h1 { margin: 0 0 12px; font-size: 28px; }
    p { font-size: 18px; line-height: 26px; }
    .gap { height: 720px; }
  </style>
</head>
<body>
  <div id="card" class="card">
    <h1 id="heading">A small reader</h1>
    <p id="literal">Keep {{.Title}} exactly as written when this line wraps on a narrow screen.</p>
    <a id="next" href="next.html">Read chapter two</a>
  </div>
  <div class="gap"></div>
  <a id="bottom" href="#heading">Return to heading</a>
</body>
</html>
```

The following Go fragment targets the [tagged public API](versions.md#integration). The caller supplies `source` and `ctx`. Check errors before inspecting display operations.

```go
func literalPage(ctx context.Context, source string) (*ownframe.Page, error) {
    page, err := ownframe.New(ownframe.Config{
        Title: "Own Browser", HTML: source, StaticHTML: true,
        Width: 960, Height: 640, RetainState: true,
    })
    if err != nil {
        return nil, err
    }
    if err := page.Redraw(ctx); err != nil {
        return nil, err
    }
    return page, nil
}
```

Inspect `page.Probe().Display()` for painted text and backgrounds. Group adjacent text operations by line when checking the paragraph. Sample a point in the card's padding away from antialiased glyphs. Repeat at width 480. Assert the link remains inside the card, the paragraph gains lines and the page scrolls to the bottom link. Record the actual line count at both sizes.

<a id="fixture-b"></a>
## B. Navigation and cancellation

Start with A. The test transport maps the following requests to deterministic responses.

| Request path on a.test | Response | Meaning |
|---|---|---|
| `/start` | 302, Location `/book/index.html` | Final URL determines the initial base |
| `/book/index.html` | 200, fixture A | First committed history entry |
| `/book/next.html` | 200, chapter below | Second entry |
| `/notes/index.html` | 200, `<h1>Notes</h1>` | Replacement destination |
| `/slow` | 200, `<h1>Late</h1>` after explicit release | Hold completion until the next page paints |
| `/missing` | 404, `<h1>Chapter missing</h1>` | Readable server error |
| `/cycle` | 302 to `/cycle` | Bounded failure |

```html
<!doctype html>
<head>
  <title>Chapter two</title>
  <base href="../notes/">
  <base href="/ignored/">
</head>
<body>
  <h1>Chapter two</h1>
  <a href="index.html">Notes</a>
</body>
```

| Document | Reference | Expected absolute URL |
|---|---|---|
| First | `next.html` | `https://a.test/book/next.html` |
| First | `../notes/index.html` | `https://a.test/notes/index.html` |
| First | `/start` | `https://a.test/start` |
| First | `?page=2` | `https://a.test/book/index.html?page=2` |
| First | `#heading` | `https://a.test/book/index.html#heading` |
| First | `//b.test/index.html` | `https://b.test/index.html` before policy checks |
| Second | `index.html` | `https://a.test/notes/index.html` |

Scroll A by a small amount that keeps its first link visible. Record the actual offset. Activate the link, return and compare the restored offset. Start `/slow`, commit Notes and then release the slow response. The shell must keep the Notes URL, the displayed heading and the selected history entry together. No pixels may display `Late`. Use a channel barrier for delivery order.

<a id="fixture-c"></a>
## C. Resource ordering and layout

Place this document at `/assets/index.html`. Return `second.css` before `first.css`. Hold the image until the text has painted.

```html
<!doctype html>
<link rel="stylesheet" href="first.css">
<link rel="stylesheet" href="second.css">
<p id="label">Chapter list</p>
<img src="tile.png" width="32" height="32" alt="Green tile">
<img src="tile.png" width="32" height="32" alt="Second tile">
<p><a id="below" href="/notes/index.html">Notes</a></p>
```

```css
/* /assets/first.css */
#label { color: #b42318; }

/* /assets/second.css */
#label { color: #175cd3; }
```

Generate one 32 × 32 opaque PNG with every pixel `#16803c` in the test harness. The last rule wins, so the text is blue. Record one shared image request and sample green pixels in both image boxes. Check that the Notes link remains at the same vertical position. Then remove both size attributes and repeat with a much taller image. Use the new painted link rectangle for hit testing.

For the import variant, redirect `first.css` to `/theme/base.css`. Its body imports `parts/type.css`. That file references `../face.woff2`. Expect `/theme/parts/type.css` and `/theme/face.woff2`. Supply a licensed font with known metrics or record the missing font path as an open prerequisite.

<a id="fixture-d"></a>
## D. Execution, callbacks and paint

### D1. A first write

Start with the engine in isolation. This example follows [Ekuma v0.6.1](https://github.com/hajimehoshi/ekuma/blob/v0.6.1/README.md). Pass in a context with a short deadline. Expect `Ready`.

```go
func expression(ctx context.Context) (string, error) {
    var vm ekuma.VM
    script, err := vm.ParseScript(ctx, "smoke.js", `["Re", "ady"].join("")`)
    if err != nil {
        return "", err
    }
    value, err := script.Evaluate(ctx)
    if err != nil {
        return "", err
    }
    return value.String(), nil
}
```

Then load the same fixture with and without the trusted runner. Pause the test harness immediately before evaluation for the initial capture.

```html
<!doctype html>
<p id="state" style="width:160px;height:32px">Waiting</p>
<script>
  const item = document.getElementById("state");
  if (item !== document.getElementById("state")) throw Error("identity");
  item.textContent = "Ready";
  if (item.textContent !== "Ready") throw Error("stale read");
</script>
```

Trusted result after evaluation is `Ready`. The network control remains `Waiting`. The public call for the first fixed-size paint experiment looks like this.

```go
text := "Ready"
err := page.PatchElement(ctx, "state", ownframe.ElementEdit{Text: &text})
```

Inspect the error before deciding the next action. For refusal, rebuild from the authoritative current document. For other errors, fail with the element and cause. To exercise refusal deterministically, inject a refusal at the render adapter and separately find a real unsupported layout. Record these two results separately.

### D2. Click and task order

```html
<!doctype html>
<button id="inc" type="button">Increment</button>
<p id="count">0</p>
<script>
  const button = document.getElementById("inc");
  const count = document.getElementById("count");
  let n = 0;
  button.addEventListener("click", () => {
    count.textContent = String(++n);
    console.log("click", n);
    Promise.resolve().then(() => console.log("promise"));
    queueMicrotask(() => console.log("microtask"));
    setTimeout(() => console.log("timer"), 0);
  });
</script>
```

For one activation, expect `click 1 → promise → microtask → timer`. Capture the trace after the timer and then issue the next activation. Check the painted number after each step. After three pointer clicks, focus the button and press Space, then Enter. Expect `3 → 4 → 5`. Verify there is only one number on screen. Do not impose a fixed ordering between a timer and a separate animation frame callback.

<a id="fixture-e"></a>
## E. Identity across edits

```html
<!doctype html>
<div id="left"><span id="same">first</span></div>
<div id="right"><span id="same">second</span></div>
<script>
  const left = document.getElementById("left");
  const right = document.getElementById("right");
  const first = document.getElementById("same");
  const initial = document.querySelectorAll("#same");
  right.appendChild(first);
  if (first !== right.lastChild) throw Error("wrapper changed");
  if (left.children.length !== 0) throw Error("copy instead of move");
  if (document.getElementById("same").textContent !== "second") throw Error("order");
  first.remove();
  if (initial.length !== 2 || initial[0] !== first) throw Error("live query result");
  first.id = "moved";
  first.textContent = "<b>literal</b>";
  left.appendChild(first);
  if (document.getElementById("moved") !== first) throw Error("lost handle");
</script>
```

Final visible order is the literal string `<b>literal</b>` above `second`. Repeat after a full redraw. Ensure there is no bold child element. Run a second variant where a listener registered before the move still receives a single click after reinsertion.

<a id="fixture-f"></a>
## F. A small application

Serve the document at `/todo/`, JavaScript at `/todo/app.js` and the JSON body `["Read"]` from `/api/items` with the corresponding MIME types.

```html
<!doctype html>
<script defer src="app.js"></script>
<form id="add"><input name="task"><button>Add</button></form>
<button id="retry" type="button">Reload list</button>
<p id="status">Loading</p>
<ul id="items"></ul>
```

```js
const list = document.getElementById("items");
const statusLine = document.getElementById("status");
function appendTask(text) {
  const row = document.createElement("li");
  row.textContent = text;
  row.addEventListener("click", () => row.remove());
  list.appendChild(row);
}
async function loadItems() {
  statusLine.textContent = "Loading";
  try {
    const response = await fetch("/api/items");
    if (!response.ok) throw Error("load failed");
    const items = await response.json();
    list.textContent = "";
    items.forEach(appendTask);
    statusLine.textContent = "Ready";
  } catch {
    statusLine.textContent = "Retry";
  }
}
document.getElementById("add").addEventListener("submit", event => {
  event.preventDefault();
  const task = new FormData(event.currentTarget).get("task");
  if (task) appendTask(task);
});
document.getElementById("retry").addEventListener("click", loadItems);
loadItems();
```

| User action or input | Expected picture | Expected transport observation |
|---|---|---|
| Open and release JSON | Ready, Read | One document, one script, one JSON request |
| Enter `Write` and submit with Enter | Read, Write | No navigation or additional request |
| Click Read | Write | No request |
| Return 500 on Reload list | Retry, Write | One more JSON request |
| Return valid JSON on retry | Ready, Read, no duplicate | Three JSON requests total |
| Start another reload and navigate away | New document remains visible | Late response ignored |

<a id="fixture-g"></a>
## G. State and isolation matrix

Use a clean temporary profile. Seed origin A with a persistent key `theme=blue`, a session key `draft=one` and a server-set Secure HttpOnly cookie `sid=fixture` scoped to `/book/`. Open tab 2 independently without an opener.

| Observation | Persistent key | Session key | Cookie on request |
|---|---|---|---|
| Tab 1 reloads A at `/book/` | blue | one | present |
| Tab 2 opens A at `/book/` | blue | absent | present |
| Tab 2 opens A at `/other/` | blue | absent | absent |
| Tab 2 opens B at `/book/` | absent | absent | absent |
| New ephemeral profile opens A | absent | absent | absent |
| Fresh tab after normal profile restart, no session restore | blue | absent | absent for this session cookie |

The cookie must never appear in `document.cookie`. Use a second controlled origin for blocked reads, successful CORS responses and failed credential checks. Record the server's request count separately from the script's ability to read the response.

<a id="measurement"></a>
## Matched release measurements

These commands specify the proposed interface for the benchmark runner in phase 11. Implement it before using the numbers. Keep fixture scripts isolated from real sites. Run from the repository root at both revisions on the same machine with fixed power mode, graphics backend, display scale, font files, refresh rate and viewport.

```sh
export GOWORK=off
out=$(mktemp -d)
git rev-parse HEAD
go version
go list -m all > "$out/modules.txt"
go build -trimpath -ldflags="-s -w" -o "$out/own-browser" ./cmd/own-browser
for cache in cold warm
do
  "$out/own-browser" -benchmark resource-load -fixture testdata/site/assets/index.html \
    -cache "$cache" -viewport 960x640 -samples 30 -results "$out/assets-$cache.json"
done
"$out/own-browser" -benchmark click-to-present -fixture testdata/site/counter.html \
  -cache warm -viewport 960x640 -samples 200 -results "$out/counter.json"
"$out/own-browser" -benchmark tab-lifecycle -fixture testdata/site/todo/index.html \
  -cache warm -viewport 960x640 -samples 50 -results "$out/tabs.json"
```

| Scenario | Start and stop | Report |
|---|---|---|
| Cold load | New process and empty browser profile per sample, navigation start to first presented text | Median and p95 ms, received bytes, requests and failed samples |
| Warm reload | One untimed priming load, same profile, normal cache policy, same endpoints | Same metrics plus revalidations and cache hits |
| Counter | Native event receipt to first presented frame containing the new number | Median and p95 ms, allocations per action, full redraw count |
| Tab lifecycle | Establish idle baseline, open and close 50 tabs in sequence, observe 30 seconds after the last close | Parent and child RSS, Go live heap, idle CPU time and wakeups per second |

Cold refers to browser state. Record OS cache state separately. If the backend only exposes draw submission, label that interval as submission latency and leave presentation latency unmeasured. Keep debug traces and Go microbenchmarks separate from release measurements. Retain raw samples, revision IDs, excluded runs with reasons and the first mismatched frame.

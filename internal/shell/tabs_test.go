package shell

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	browser "github.com/chinmay-sawant/own-browser"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/own-browser/internal/session"
)

func TestTabStableIDsAndCommands(t *testing.T) {
	// P08.01 & P08.05: stable tab IDs independent of display order, keyboard tab commands,
	// blank tab focuses address bar.
	h := liveHost(t)
	ctx := t.Context()

	tab1 := h.ActiveTab()
	if tab1 == nil || tab1.ID == 0 {
		t.Fatal("expected initial tab with non-zero stable ID")
	}

	// Ctrl+T opens a blank tab and focuses #ob-address.
	if err := h.onKeyDown(ctx, "ctrl+t"); err != nil {
		t.Fatal(err)
	}
	tab2 := h.ActiveTab()
	if tab2.ID == tab1.ID || !tab2.blank {
		t.Fatalf("expected distinct blank tab2, got id=%d blank=%v", tab2.ID, tab2.blank)
	}
	if got := h.page.Form().FocusID(); got != "ob-address" {
		t.Fatalf("blank tab focus = %q, want ob-address", got)
	}

	// Open a third tab.
	if err := h.onKeyDown(ctx, "ctrl+t"); err != nil {
		t.Fatal(err)
	}
	tab3 := h.ActiveTab()
	if tab3.ID <= tab2.ID {
		t.Fatalf("expected strictly increasing tab IDs: %d, %d, %d", tab1.ID, tab2.ID, tab3.ID)
	}

	// Ctrl+Tab wraps from tab3 -> tab1; Ctrl+Shift+Tab goes back to tab3.
	if err := h.onKeyDown(ctx, "ctrl+tab"); err != nil {
		t.Fatal(err)
	}
	if h.ActiveTab().ID != tab1.ID {
		t.Fatalf("ctrl+tab expected tab1 (%d), got %d", tab1.ID, h.ActiveTab().ID)
	}
	if err := h.onKeyDown(ctx, "ctrl+shift+tab"); err != nil {
		t.Fatal(err)
	}
	if h.ActiveTab().ID != tab3.ID {
		t.Fatalf("ctrl+shift+tab expected tab3 (%d), got %d", tab3.ID, h.ActiveTab().ID)
	}

	// Close tab1 (non-active): tab2 and tab3 retain their stable IDs.
	if !h.CloseTab(ctx, tab1.ID) {
		t.Fatal("CloseTab(tab1) returned false")
	}
	tabs := h.Tabs()
	if len(tabs) != 2 || tabs[0].ID != tab2.ID || tabs[1].ID != tab3.ID {
		t.Fatalf("stable IDs changed after closing tab1: %+v", tabs)
	}
	if h.ActiveTab().ID != tab3.ID {
		t.Fatalf("closing inactive tab1 changed active tab to %d", h.ActiveTab().ID)
	}

	// Ctrl+W closes active tab3 -> activates adjacent tab2.
	if err := h.onKeyDown(ctx, "ctrl+w"); err != nil {
		t.Fatal(err)
	}
	if h.ActiveTab().ID != tab2.ID || len(h.Tabs()) != 1 {
		t.Fatalf("ctrl+w expected tab2 (%d), got active=%d count=%d", tab2.ID, h.ActiveTab().ID, len(h.Tabs()))
	}
}

func TestTabSwitchPreservesScrollFocusAndInputWithoutReplay(t *testing.T) {
	// P08.02: switch between documents with different scroll positions and unsent input;
	// restore scroll, focus, and active control without replaying scripts.
	h := liveHost(t)
	ctx := t.Context()

	// Tab A loads todo/, records script boot count, types unsent input, scrolls down.
	tabA := h.ActiveTab()
	pA := visitDemo(t, h, "todo/")
	awaitPage(t, h, func() bool { return !pA.runtime.Pending() })
	evalPage(t, h, `
		window.__bootCount = (window.__bootCount || 0) + 1;
		for (let i = 0; i < 40; i++) {
			const p = document.createElement("p");
			p.textContent = "Line " + i;
			document.body.appendChild(p);
		}
	`)
	inputNode, _ := pA.runtime.Document().QuerySelector("input")
	inputBox := liveBox(t, pA, inputNode)
	clickLive(t, h, inputBox)
	if err := h.page.Edit().Type(ctx, "unsent-draft-A"); err != nil {
		t.Fatal(err)
	}
	h.page.Scroll().SetScrollOffset(0, 140)
	_, scrollBeforeA := h.page.Scroll().ScrollOffset()
	focusBeforeA := h.page.Form().FocusID()
	if scrollBeforeA == 0 || focusBeforeA == "" {
		t.Fatalf("expected non-zero scroll (%d) and focus (%q) in tab A", scrollBeforeA, focusBeforeA)
	}

	// Open Tab B, load d1, scroll to a different offset.
	tabB := h.OpenNewTab(ctx)
	pB := visitDemo(t, h, "d1")
	evalPage(t, h, `
		window.__bootCount = (window.__bootCount || 0) + 1;
		for (let i = 0; i < 40; i++) {
			const p = document.createElement("p");
			p.textContent = "Line " + i;
			document.body.appendChild(p);
		}
	`)
	h.page.Scroll().SetScrollOffset(0, 45)
	_, scrollBeforeB := h.page.Scroll().ScrollOffset()

	// Switch back to Tab A: scroll, focus, and unsent input must be restored without replaying scripts.
	if !h.SwitchToTab(ctx, tabA.ID) {
		t.Fatal("SwitchToTab(tabA) failed")
	}
	if h.live != pA {
		t.Fatal("tab A VM was recreated instead of preserved")
	}
	_, scrollAfterA := h.page.Scroll().ScrollOffset()
	if scrollAfterA != scrollBeforeA {
		t.Fatalf("tab A scroll = %d, want %d", scrollAfterA, scrollBeforeA)
	}
	if got := h.page.Form().FocusID(); got != focusBeforeA {
		t.Fatalf("tab A focus = %q, want %q", got, focusBeforeA)
	}
	if got := h.page.Form().FormValue(focusBeforeA); got != "unsent-draft-A" {
		t.Fatalf("tab A unsent input = %q, want unsent-draft-A", got)
	}
	bootA, err := pA.runtime.Eval(ctx, "check.js", `String(window.__bootCount)`)
	if err != nil || bootA != "1" {
		t.Fatalf("tab A script replayed: bootCount=%q err=%v", bootA, err)
	}

	// Switch back to Tab B: scroll and VM preserved without replay.
	if !h.SwitchToTab(ctx, tabB.ID) {
		t.Fatal("SwitchToTab(tabB) failed")
	}
	if h.live != pB {
		t.Fatal("tab B VM was recreated instead of preserved")
	}
	_, scrollAfterB := h.page.Scroll().ScrollOffset()
	if scrollAfterB != scrollBeforeB {
		t.Fatalf("tab B scroll = %d, want %d", scrollAfterB, scrollBeforeB)
	}
	bootB, err := pB.runtime.Eval(ctx, "check.js", `String(window.__bootCount)`)
	if err != nil || bootB != "1" {
		t.Fatalf("tab B script replayed: bootCount=%q err=%v", bootB, err)
	}
}

func TestTabCloseCancelsPendingFetchAndCloseRace(t *testing.T) {
	// P08.03: Close active tab during a fetch; adjacent tab receives no callback.
	t.Run("close_cancels_pending_fetch", func(t *testing.T) {
		h := liveHost(t)
		ctx := t.Context()

		_, site, err := browser.LoadChapter("/todo/")
		if err != nil {
			t.Fatal(err)
		}
		started := make(chan struct{})
		canceled := make(chan struct{})
		var reqCount atomic.Int32
		h.fixtureTransport = localRoundTrip(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/items" && reqCount.Add(1) == 2 {
				close(started)
				<-req.Context().Done()
				close(canceled)
				return nil, req.Context().Err()
			}
			return site.RoundTrip(req)
		})

		// Tab 1 (adjacent tab) loads d1.
		tabAdjacent := h.ActiveTab()
		pAdj := visitDemo(t, h, "d1")
		pAdj.runtime.Console().Clear()

		// Tab 2 (active tab) loads todo/ and starts a slow fetch.
		tabClosing := h.OpenNewTab(ctx)
		pClosing := visitDemo(t, h, "todo/")
		awaitPage(t, h, func() bool { return !pClosing.runtime.Pending() })

		retryBtn := pClosing.runtime.Document().GetElementByID("retry")
		clickLive(t, h, liveBox(t, pClosing, retryBtn))
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("expected pending fetch to start")
		}

		// Close active tab 2 while fetch is in flight.
		h.CloseTab(ctx, tabClosing.ID)
		select {
		case <-canceled:
		case <-time.After(3 * time.Second):
			t.Fatal("closing tab did not cancel pending fetch")
		}
		if !pClosing.runtime.Disposed() {
			t.Fatal("closed tab VM was not disposed")
		}
		if h.ActiveTab().ID != tabAdjacent.ID || h.live != pAdj {
			t.Fatal("expected adjacent tab to become active cleanly")
		}
		if err := h.onTick(ctx); err != nil {
			t.Fatal(err)
		}
		if got := pAdj.runtime.Console().Entries(); len(got) != 0 || contentText(t, h) != "Ready" {
			t.Fatalf("adjacent tab received stray state: console=%q text=%q", got, contentText(t, h))
		}
	})

	// P08.14: Replay the close race with tabs A, B, and C.
	// Close B, switch to C, deliver a late result for B -> C keeps its own address and body.
	t.Run("close_race_ABC", func(t *testing.T) {
		h := liveHost(t)
		ctx := t.Context()

		tr := newGatedTransport(map[string]mockResponse{
			"/a":    {contentType: "text/html", body: []byte(`<!doctype html><title>Page A</title><h1>Origin A</h1>`)},
			"/b":    {contentType: "text/html", body: []byte(`<!doctype html><title>Page B</title><h1>Origin B</h1>`)},
			"/slow": {contentType: "text/html", body: []byte(`<!doctype html><title>Late B</title><h1>Late From B</h1>`)},
			"/c":    {contentType: "text/html", body: []byte(`<!doctype html><title>Page C</title><h1>Origin C</h1>`)},
		})
		h.client = resource.NewClientWithTransport(tr)

		openStatic := func(raw string) {
			u, _ := navigation.Parse(raw)
			h.open(u, false, false)
			select {
			case res := <-h.results:
				h.finish(ctx, res)
			case <-time.After(3 * time.Second):
				t.Fatalf("timed out loading %s", raw)
			}
		}

		// Open Tab A, Tab B, Tab C.
		tabA := h.ActiveTab()
		openStatic("https://a.test/a")

		tabB := h.OpenNewTab(ctx)
		openStatic("https://a.test/b")

		tabC := h.OpenNewTab(ctx)
		openStatic("https://a.test/c")

		// Switch to B and start a pending navigation to /slow.
		h.SwitchToTab(ctx, tabB.ID)
		slowURL, _ := navigation.Parse("https://a.test/slow")
		_, pendingID := tabB.history.Begin(ctx, false)
		lateEntry := navigation.Entry{
			URL:    slowURL,
			Base:   slowURL,
			Title:  "Late B",
			HTML:   "<!doctype html><h1>Late From B</h1>",
			Status: 200,
		}

		// Close B and switch to C.
		h.CloseTab(ctx, tabB.ID)
		h.SwitchToTab(ctx, tabC.ID)

		// Deliver the late result for B after B is closed and C is active.
		h.finish(ctx, result{
			tabID: tabB.ID,
			id:    pendingID,
			entry: lateEntry,
		})

		if h.ActiveTab().ID != tabC.ID {
			t.Fatalf("active tab = %d, want C (%d)", h.ActiveTab().ID, tabC.ID)
		}
		if h.addressText != "https://a.test/c" {
			t.Fatalf("tab C address corrupted to %q", h.addressText)
		}
		if body := contentText(t, h); !strings.Contains(body, "Origin C") || strings.Contains(body, "Late From B") {
			t.Fatalf("tab C body corrupted: %q", body)
		}
		if tabA.closed {
			t.Fatal("tab A should still be open")
		}
	})
}

func TestHiddenTabAnimationThrottling(t *testing.T) {
	// P08.04: Throttle hidden tab animation work; restored tab repaints current state
	// without replaying a hidden backlog.
	h := liveHost(t)
	ctx := t.Context()

	tabA := h.ActiveTab()
	pA := visitDemo(t, h, "d1")
	evalPage(t, h, `
		window.__frames = 0;
		function step() {
			window.__frames++;
			document.getElementById("state").textContent = "Frame " + window.__frames;
			requestAnimationFrame(step);
		}
		requestAnimationFrame(step);
	`)

	// Tick twice while visible -> 2 frames run.
	_ = h.onTick(ctx)
	_ = h.onTick(ctx)
	beforeHide, err := pA.runtime.Eval(ctx, "frames.js", `String(window.__frames)`)
	if err != nil || beforeHide != "2" {
		t.Fatalf("expected 2 visible frames, got %q err=%v", beforeHide, err)
	}

	// Switch to Tab B (Tab A is now hidden) and tick 20 times.
	_ = h.OpenNewTab(ctx)
	for range 20 {
		_ = h.onTick(ctx)
	}
	whileHidden, err := pA.runtime.Eval(ctx, "frames.js", `String(window.__frames)`)
	if err != nil || whileHidden != "2" {
		t.Fatalf("hidden tab ran animations while hidden: frames=%q (want 2)", whileHidden)
	}

	// Restore Tab A and tick once: must advance by exactly 1 frame (3), NOT replay 20 backlog frames.
	h.SwitchToTab(ctx, tabA.ID)
	_ = h.onTick(ctx)
	afterRestore, err := pA.runtime.Eval(ctx, "frames.js", `String(window.__frames)`)
	if err != nil || afterRestore != "3" {
		t.Fatalf("restored tab replayed hidden backlog: frames=%q (want 3)", afterRestore)
	}
	if !strings.Contains(contentText(t, h), "Frame 3") {
		t.Fatalf("restored tab did not repaint current state: %q", contentText(t, h))
	}
}

func TestFixtureGStateAndIsolationMatrix(t *testing.T) {
	// P08.G: Complete Fixture G state and isolation matrix across tabs, reloads,
	// origins, ephemeral profile, and normal profile restart.
	profileDir := t.TempDir()
	ephemeralDir := t.TempDir()

	fixtureHTML := `<!doctype html>
<title>Fixture G</title>
<p id="out">init</p>
<script>
window.__readState = () => JSON.stringify({
	local: localStorage.getItem("theme"),
	session: sessionStorage.getItem("draft"),
	docCookie: document.cookie
});
</script>`

	// Server tracks every request's Cookie header separately from script visibility.
	type serverObs struct {
		path      string
		host      string
		cookieHdr string
	}
	var mu sync.Mutex
	var obs []serverObs
	var corsRequests atomic.Int32

	makeTransport := func(jar *session.CookieJar, cache *resource.HTTPCache, profileID uint64) http.RoundTripper {
		base := localRoundTrip(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			obs = append(obs, serverObs{
				path:      req.URL.Path,
				host:      req.URL.Host,
				cookieHdr: req.Header.Get("Cookie"),
			})
			mu.Unlock()

			hdr := make(http.Header)
			hdr.Set("Content-Type", "text/html")
			if req.URL.Host == "a.test" && req.URL.Path == "/book/" {
				hdr.Add("Set-Cookie", "sid=fixture; Path=/book/; Secure; HttpOnly; SameSite=Strict")
				hdr.Set("Cache-Control", "max-age=60")
			} else if req.URL.Host == "b.test" && req.URL.Path == "/book/" {
				hdr.Set("Cache-Control", "max-age=60")
			} else if req.URL.Host == "b.test" && strings.HasPrefix(req.URL.Path, "/api/") {
				corsRequests.Add(1)
				hdr.Set("Content-Type", "application/json")
				switch req.URL.Path {
				case "/api/cors-ok":
					hdr.Set("Access-Control-Allow-Origin", "https://a.test")
				case "/api/cors-cred-fail":
					hdr.Set("Access-Control-Allow-Origin", "*")
					hdr.Set("Access-Control-Allow-Credentials", "true")
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     hdr,
					Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(strings.NewReader(fixtureHTML)),
			}, nil
		})
		return localRoundTrip(func(req *http.Request) (*http.Response, error) {
			if jar != nil {
				if c := jar.CookieHeader(req.URL, req.URL, req.Method, true, time.Now()); c != "" {
					req.Header.Set("Cookie", c)
				}
			}
			var resp *http.Response
			var err error
			if cache != nil && req.URL.Path != "/book/" {
				o, oerr := policy.OriginFromURL(req.URL)
				if oerr == nil {
					if pk, pkErr := policy.NewPersistentKey(profileID, o); pkErr == nil {
						resp, err = cache.Do(req.Context(), pk, base, req)
					}
				}
			}
			if resp == nil && err == nil {
				resp, err = base.RoundTrip(req)
			}
			if err != nil {
				return nil, err
			}
			if jar != nil {
				if sc := resp.Header.Values("Set-Cookie"); len(sc) > 0 {
					jar.SetFromHeader(req.URL, sc, time.Now())
				}
			}
			return resp, nil
		})
	}

	openFixtureG := func(t *testing.T, h *browserHost, tr http.RoundTripper, rawURL string) (localVal, sessionVal, docCookie, serverCookie string) {
		t.Helper()
		u, err := navigation.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, u.String(), nil)
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		bodyBytes, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		mu.Lock()
		last := obs[len(obs)-1]
		mu.Unlock()
		serverCookie = last.cookieHdr

		entry, disc, err := staticDocument(resource.Response{
			URL:    u,
			Status: resp.StatusCode,
			Header: resp.Header,
			Body:   string(bodyBytes),
		}, true)
		if err != nil {
			t.Fatal(err)
		}
		// Attach a trusted fixture capability carrying the HTML source.
		_, trustedFixture, err := browser.LoadChapter("/d1")
		if err != nil {
			t.Fatal(err)
		}
		_ = trustedFixture
		// Use a custom trusted fixture via loadDocument or eval directly with Fixture G runtime.
		// Start live runtime on the tab using the fixture's script engine.
		ctx := t.Context()
		_, id := h.history.Begin(ctx, false)
		h.history.Commit(id, entry, 0)
		h.showEntry(ctx, entry, disc)

		localB, sessionB, getCookie, setCookie := h.storageForTab(h.ActiveTab(), u)
		_ = setCookie
		if localB != nil {
			if v, ok := localB.GetItem("theme"); ok {
				localVal = v
			} else {
				localVal = "absent"
			}
		} else {
			localVal = "absent"
		}
		if sessionB != nil {
			if v, ok := sessionB.GetItem("draft"); ok {
				sessionVal = v
			} else {
				sessionVal = "absent"
			}
		} else {
			sessionVal = "absent"
		}
		if getCookie != nil {
			docCookie = getCookie()
		}
		return localVal, sessionVal, docCookie, serverCookie
	}

	// Open durable profile in profileDir.
	prof1, err := session.OpenProfile(session.ProfileConfig{ID: 1, Dir: profileDir})
	if err != nil {
		t.Fatal(err)
	}
	h1 := liveHost(t)
	h1.profile = prof1
	h1.allowOrigin = func(u *url.URL) bool {
		return u != nil && u.Scheme == "https" && (u.Host == "a.test" || u.Host == "b.test")
	}
	tr1 := makeTransport(prof1.Cookies, h1.cache, prof1.ID)

	// Seed origin A in Tab 1 at https://a.test/book/ via real JS execution on a trusted page!
	tab1 := h1.ActiveTab()
	pSeed := visitDemo(t, h1, "d1")
	evalPage(t, h1, `
		localStorage.setItem("theme", "blue");
		sessionStorage.setItem("draft", "one");
	`)
	// Hit /book/ once to receive server-set Secure HttpOnly cookie sid=fixture.
	_, _, docC0, _ := openFixtureG(t, h1, tr1, "https://a.test/book/")
	if strings.Contains(docC0, "sid=fixture") {
		t.Fatalf("HttpOnly cookie leaked into document.cookie: %q", docC0)
	}
	_ = pSeed

	type matrixRow struct {
		name      string
		local     string
		session   string
		cookieReq string
		docCookie string
	}
	var matrix []matrixRow
	presentOrAbsent := func(hdr string) string {
		if strings.Contains(hdr, "sid=fixture") {
			return "present"
		}
		return "absent"
	}

	// Row 1: Tab 1 reloads A at /book/
	l, s, dc, sc := openFixtureG(t, h1, tr1, "https://a.test/book/")
	matrix = append(matrix, matrixRow{"Tab 1 reloads A at /book/", l, s, presentOrAbsent(sc), dc})
	if l != "blue" || s != "one" || presentOrAbsent(sc) != "present" || strings.Contains(dc, "sid=") {
		t.Fatalf("Row 1 mismatch: local=%s session=%s reqCookie=%q docCookie=%q", l, s, sc, dc)
	}

	// Row 2: Tab 2 (opened independently) opens A at /book/
	tab2 := h1.OpenNewTab(t.Context())
	if tab2.ID == tab1.ID {
		t.Fatal("tab2 must have distinct ID from tab1")
	}
	l, s, dc, sc = openFixtureG(t, h1, tr1, "https://a.test/book/")
	matrix = append(matrix, matrixRow{"Tab 2 opens A at /book/", l, s, presentOrAbsent(sc), dc})
	if l != "blue" || s != "absent" || presentOrAbsent(sc) != "present" || strings.Contains(dc, "sid=") {
		t.Fatalf("Row 2 mismatch: local=%s session=%s reqCookie=%q docCookie=%q", l, s, sc, dc)
	}

	// Row 3: Tab 2 opens A at /other/
	l, s, dc, sc = openFixtureG(t, h1, tr1, "https://a.test/other/")
	matrix = append(matrix, matrixRow{"Tab 2 opens A at /other/", l, s, presentOrAbsent(sc), dc})
	if l != "blue" || s != "absent" || presentOrAbsent(sc) != "absent" || strings.Contains(dc, "sid=") {
		t.Fatalf("Row 3 mismatch: local=%s session=%s reqCookie=%q docCookie=%q", l, s, sc, dc)
	}

	// Row 4: Tab 2 opens B at /book/
	l, s, dc, sc = openFixtureG(t, h1, tr1, "https://b.test/book/")
	matrix = append(matrix, matrixRow{"Tab 2 opens B at /book/", l, s, presentOrAbsent(sc), dc})
	if l != "absent" || s != "absent" || presentOrAbsent(sc) != "absent" || strings.Contains(dc, "sid=") {
		t.Fatalf("Row 4 mismatch: local=%s session=%s reqCookie=%q docCookie=%q", l, s, sc, dc)
	}

	// Row 5: New ephemeral profile opens A at /book/
	profEph, err := session.OpenProfile(session.ProfileConfig{ID: 2, Dir: ephemeralDir, Ephemeral: true})
	if err != nil {
		t.Fatal(err)
	}
	hEph := liveHost(t)
	hEph.profile = profEph
	trEph := makeTransport(profEph.Cookies, hEph.cache, profEph.ID)
	l, s, dc, sc = openFixtureG(t, hEph, trEph, "https://a.test/book/")
	matrix = append(matrix, matrixRow{"New ephemeral profile opens A", l, s, presentOrAbsent(sc), dc})
	if l != "absent" || s != "absent" || presentOrAbsent(sc) != "absent" || strings.Contains(dc, "sid=") {
		t.Fatalf("Row 5 mismatch: local=%s session=%s reqCookie=%q docCookie=%q", l, s, sc, dc)
	}
	hEph.close()
	ephFiles, err := os.ReadDir(ephemeralDir)
	if err != nil || len(ephFiles) != 0 {
		t.Fatalf("ephemeral profile left %d files (err=%v)", len(ephFiles), err)
	}

	// Close normal profile h1 and reopen fresh profile from profileDir (restart without session restore).
	h1.close()
	prof2, err := session.OpenProfile(session.ProfileConfig{ID: 1, Dir: profileDir})
	if err != nil {
		t.Fatal(err)
	}
	h2 := liveHost(t)
	h2.profile = prof2
	tr2 := makeTransport(prof2.Cookies, h2.cache, prof2.ID)

	// Row 6: Fresh tab after normal profile restart, no session restore.
	l, s, dc, sc = openFixtureG(t, h2, tr2, "https://a.test/book/")
	matrix = append(matrix, matrixRow{"Fresh tab after normal profile restart", l, s, presentOrAbsent(sc), dc})
	if l != "blue" || s != "absent" || presentOrAbsent(sc) != "absent" || strings.Contains(dc, "sid=") {
		t.Fatalf("Row 6 mismatch: local=%s session=%s reqCookie=%q docCookie=%q", l, s, sc, dc)
	}

	// Verify document.cookie in real JS runtime never sees HttpOnly sid=fixture.
	pJS := visitDemo(t, h2, "d1")
	jsObs, err := pJS.runtime.Eval(t.Context(), "fixture-g.js", `JSON.stringify({
		local: localStorage.getItem("theme"),
		session: sessionStorage.getItem("draft"),
		cookie: document.cookie
	})`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsObs, `"local":"blue"`) || !strings.Contains(jsObs, `"session":null`) || strings.Contains(jsObs, "sid=") {
		t.Fatalf("unexpected JS observation after restart: %s", jsObs)
	}

	// Log Fixture G matrix and relative profile directory filenames (never real user profile).
	dirEntries, err := os.ReadDir(profileDir)
	if err != nil {
		t.Fatal(err)
	}
	var relFiles []string
	for _, e := range dirEntries {
		relFiles = append(relFiles, e.Name())
	}
	for _, row := range matrix {
		t.Logf("Fixture G | %-40s | local=%-6s | session=%-6s | reqCookie=%-7s | docCookie=%q",
			row.name, row.local, row.session, row.cookieReq, row.docCookie)
	}
	t.Logf("Durable profile relative files: %v | Ephemeral profile files: %d", relFiles, len(ephFiles))
}

package session

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	return u
}

func mustOrigin(t *testing.T, raw string) policy.Origin {
	t.Helper()
	o, err := policy.ParseOrigin(raw)
	if err != nil {
		t.Fatalf("policy.ParseOrigin(%q): %v", raw, err)
	}
	return o
}

func TestCookieJarVisibilityAndPolicy(t *testing.T) {
	jar := NewCookieJar()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	bookURL := mustURL(t, "https://a.test/book/index.html")
	otherPathURL := mustURL(t, "https://a.test/other/index.html")
	httpBookURL := mustURL(t, "http://a.test/book/index.html")
	subURL := mustURL(t, "https://sub.a.test/book/index.html")
	bURL := mustURL(t, "https://b.test/book/index.html")

	jar.SetFromHeader(bookURL, []string{
		"sid=fixture; Path=/book/; Secure; HttpOnly; SameSite=Strict",
		"vis=hello; Path=/book/; Secure; SameSite=Lax",
		"wide=ok; Domain=a.test; Path=/; Secure; SameSite=None",
		"exp=soon; Path=/; Max-Age=60",
		"badnone=no; Path=/; SameSite=None", // rejected: SameSite=None without Secure
	}, now)

	// Server visibility on https://a.test/book/ (same-site): includes sid (HttpOnly), vis, wide, exp.
	hdr := jar.CookieHeader(bookURL, bookURL, http.MethodGet, true, now)
	for _, want := range []string{"sid=fixture", "vis=hello", "wide=ok", "exp=soon"} {
		if !strings.Contains(hdr, want) {
			t.Fatalf("server Cookie header %q missing %q", hdr, want)
		}
	}
	if strings.Contains(hdr, "badnone=") {
		t.Fatalf("SameSite=None without Secure should be rejected, got %q", hdr)
	}

	// document.cookie visibility: NEVER includes HttpOnly cookie sid=fixture.
	docCookie := jar.DocumentCookie(bookURL, now)
	if strings.Contains(docCookie, "sid=") {
		t.Fatalf("HttpOnly cookie leaked to document.cookie: %q", docCookie)
	}
	if !strings.Contains(docCookie, "vis=hello") || !strings.Contains(docCookie, "wide=ok") {
		t.Fatalf("expected non-HttpOnly cookies in document.cookie, got %q", docCookie)
	}

	// Script cannot overwrite HttpOnly cookie or set HttpOnly attribute.
	if err := jar.SetFromScript(bookURL, "sid=evil; Path=/book/", now); !errors.Is(err, ErrCookieRejected) {
		t.Fatalf("expected script overwrite of HttpOnly cookie to fail, got %v", err)
	}
	if err := jar.SetFromScript(bookURL, "js_http=1; HttpOnly", now); !errors.Is(err, ErrCookieRejected) {
		t.Fatalf("expected script setting HttpOnly cookie to fail, got %v", err)
	}
	if err := jar.SetFromScript(bookURL, "js_ok=42; Path=/book/", now); err != nil {
		t.Fatalf("valid script cookie failed: %v", err)
	}
	if !strings.Contains(jar.DocumentCookie(bookURL, now), "js_ok=42") {
		t.Fatalf("expected js_ok=42 in document.cookie")
	}

	// Path scoping: /other/ must not receive /book/-scoped sid or vis.
	otherHdr := jar.CookieHeader(otherPathURL, otherPathURL, http.MethodGet, true, now)
	if strings.Contains(otherHdr, "sid=") || strings.Contains(otherHdr, "vis=") {
		t.Fatalf("/other/ received /book/ cookies: %q", otherHdr)
	}
	if !strings.Contains(otherHdr, "wide=ok") {
		t.Fatalf("/other/ missing root-scoped wide=ok: %q", otherHdr)
	}

	// Secure flag: HTTP request must not receive Secure cookies.
	httpHdr := jar.CookieHeader(httpBookURL, httpBookURL, http.MethodGet, true, now)
	if strings.Contains(httpHdr, "sid=") || strings.Contains(httpHdr, "vis=") || strings.Contains(httpHdr, "wide=") {
		t.Fatalf("Secure cookies sent over HTTP: %q", httpHdr)
	}
	if !strings.Contains(httpHdr, "exp=soon") {
		t.Fatalf("non-Secure cookie missing over HTTP: %q", httpHdr)
	}

	// Domain scoping: subdomain gets Domain=a.test cookie, NOT host-only sid/vis; b.test gets nothing.
	subHdr := jar.CookieHeader(subURL, subURL, http.MethodGet, true, now)
	if !strings.Contains(subHdr, "wide=ok") || strings.Contains(subHdr, "sid=") {
		t.Fatalf("unexpected subdomain cookies: %q", subHdr)
	}
	if bHdr := jar.CookieHeader(bURL, bURL, http.MethodGet, true, now); bHdr != "" {
		t.Fatalf("b.test should receive no cookies, got %q", bHdr)
	}

	// SameSite checks for cross-site request from b.test -> a.test:
	// 1. Top-level GET navigation: Strict blocked, Lax allowed, None+Secure allowed.
	crossNav := jar.CookieHeader(bookURL, bURL, http.MethodGet, true, now)
	if strings.Contains(crossNav, "sid=") {
		t.Fatalf("SameSite=Strict cookie sent on cross-site navigation: %q", crossNav)
	}
	if !strings.Contains(crossNav, "vis=hello") || !strings.Contains(crossNav, "wide=ok") {
		t.Fatalf("expected Lax and None+Secure on cross-site top-level GET, got %q", crossNav)
	}
	// 2. Cross-site subresource/POST: Strict & Lax blocked, only None+Secure sent.
	crossSub := jar.CookieHeader(bookURL, bURL, http.MethodPost, false, now)
	if strings.Contains(crossSub, "sid=") || strings.Contains(crossSub, "vis=") {
		t.Fatalf("Strict/Lax cookie sent on cross-site POST: %q", crossSub)
	}
	if !strings.Contains(crossSub, "wide=ok") {
		t.Fatalf("expected None+Secure cookie on cross-site POST, got %q", crossSub)
	}

	// Expiry: after 61s, exp=soon is evicted.
	later := now.Add(61 * time.Second)
	if strings.Contains(jar.CookieHeader(bookURL, bookURL, http.MethodGet, true, later), "exp=") {
		t.Fatalf("expired cookie was still returned")
	}

	// Session cookies are not included in persistent snapshot.
	snap := jar.PersistentSnapshot(now)
	for _, c := range snap {
		if c.Name == "sid" {
			t.Fatalf("session cookie sid should not be in persistent snapshot")
		}
	}
}

func TestLocalStorageOriginPortsTable(t *testing.T) {
	// P08.15: implicit HTTPS port, explicit 443, and 8443.
	// Only the first two share localStorage.
	dir := t.TempDir()
	store, err := NewStorageStore(dir, false, 0, nil)
	if err != nil {
		t.Fatal(err)
	}

	seedOrigin := mustOrigin(t, "https://a.test/book/")
	seedKey, err := policy.NewPersistentKey(1, seedOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLocal(seedKey, "theme", "blue"); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		rawURL    string
		wantValue string
		wantFound bool
	}{
		{"implicit_https_443", "https://a.test/other/", "blue", true},
		{"explicit_https_443", "https://a.test:443/book/", "blue", true},
		{"distinct_port_8443", "https://a.test:8443/book/", "", false},
		{"distinct_scheme_http", "http://a.test/book/", "", false},
		{"distinct_host_b", "https://b.test/book/", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := mustOrigin(t, tc.rawURL)
			pk, err := policy.NewPersistentKey(1, o)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := store.GetLocal(pk, "theme")
			if ok != tc.wantFound || got != tc.wantValue {
				t.Fatalf("GetLocal(%s) = (%q, %v), want (%q, %v)", tc.rawURL, got, ok, tc.wantValue, tc.wantFound)
			}
		})
	}
}

func TestSessionStorageTabIsolationAndClose(t *testing.T) {
	// P08.10: sessionStorage per (profile, tab, origin).
	store, err := NewStorageStore("", true, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	originA := mustOrigin(t, "https://a.test/book/")
	originB := mustOrigin(t, "https://b.test/book/")

	skTab1A, err := policy.NewSessionKey(1, 1, originA)
	if err != nil {
		t.Fatal(err)
	}
	skTab2A, err := policy.NewSessionKey(1, 2, originA)
	if err != nil {
		t.Fatal(err)
	}
	skTab1B, err := policy.NewSessionKey(1, 1, originB)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.SetSession(skTab1A, "draft", "one"); err != nil {
		t.Fatal(err)
	}

	// Same tab + same origin (e.g. reload) sees "one".
	if got, ok := store.GetSession(skTab1A, "draft"); !ok || got != "one" {
		t.Fatalf("tab 1 reload: got (%q, %v), want (one, true)", got, ok)
	}
	// Independently opened tab 2 on same origin does NOT see tab 1's draft.
	if got, ok := store.GetSession(skTab2A, "draft"); ok {
		t.Fatalf("tab 2 leaked tab 1 sessionStorage: %q", got)
	}
	// Same tab on different origin B does NOT see origin A's draft.
	if got, ok := store.GetSession(skTab1B, "draft"); ok {
		t.Fatalf("origin B leaked origin A sessionStorage: %q", got)
	}

	// Final tab close clears tab 1's sessionStorage.
	store.ClearSessionTab(1, 1)
	if got, ok := store.GetSession(skTab1A, "draft"); ok {
		t.Fatalf("closed tab 1 retained sessionStorage: %q", got)
	}
}

func TestStorageCommitFailureRecoveryAndQuota(t *testing.T) {
	// P08.11 & P08.16: Quota enforcement, atomic write failure recovery, zero orphaned temp files.
	dir := t.TempDir()
	originA := mustOrigin(t, "https://a.test/")
	pkA, err := policy.NewPersistentKey(1, originA)
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: Save "blue" and reopen in a fresh store.
	s1, err := NewStorageStore(dir, false, 64, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.SetLocal(pkA, "theme", "blue"); err != nil {
		t.Fatal(err)
	}

	// Quota check: value exceeding 64 bytes fails without replacing "blue".
	if err := s1.SetLocal(pkA, "theme", strings.Repeat("x", 100)); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}
	if got, ok := s1.GetLocal(pkA, "theme"); !ok || got != "blue" {
		t.Fatalf("after quota failure, got (%q, %v), want (blue, true)", got, ok)
	}

	// Step 2: Reopen in fresh store, confirm "blue", then inject write failure before rename.
	writeErr := errors.New("injected disk full before rename")
	s2, err := NewStorageStore(dir, false, 64, func(tmpPath string) error {
		return writeErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := s2.GetLocal(pkA, "theme"); !ok || got != "blue" {
		t.Fatalf("after first reopen, got (%q, %v), want (blue, true)", got, ok)
	}

	err = s2.SetLocal(pkA, "theme", "green")
	if !errors.Is(err, writeErr) {
		t.Fatalf("expected injected write error, got %v", err)
	}
	// In-memory state rolled back to "blue".
	if got, ok := s2.GetLocal(pkA, "theme"); !ok || got != "blue" {
		t.Fatalf("in-memory state corrupted after failed write: (%q, %v)", got, ok)
	}

	// Inspect directory: only storage.json, zero orphaned .tmp-* files.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("orphaned temp file left behind: %s", e.Name())
		}
	}
	t.Logf("profile dir after injected write failure: files=%v err=%v", names, err)

	// Step 3: Reopen in a third fresh store; "blue" must still be readable.
	s3, err := NewStorageStore(dir, false, 64, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := s3.GetLocal(pkA, "theme"); !ok || got != "blue" {
		t.Fatalf("after restart following write failure, got (%q, %v), want (blue, true)", got, ok)
	}
}

func TestEphemeralProfileLeavesZeroFiles(t *testing.T) {
	// P08.13: Ephemeral profile leaves zero files in clean temp profile dir after exit.
	dir := t.TempDir()
	prof, err := OpenProfile(ProfileConfig{
		ID:        99,
		Dir:       dir,
		Ephemeral: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	originA := mustOrigin(t, "https://a.test/book/")
	pkA, _ := prof.PersistentKey(originA)
	skA, _ := prof.SessionKey(1, originA)

	if err := prof.Storage.SetLocal(pkA, "theme", "blue"); err != nil {
		t.Fatal(err)
	}
	if err := prof.Storage.SetSession(skA, "draft", "one"); err != nil {
		t.Fatal(err)
	}
	prof.Cookies.SetFromHeader(mustURL(t, "https://a.test/book/"), []string{
		"sid=ephemeral; Path=/book/; Secure; HttpOnly; Max-Age=3600",
	}, time.Now())
	if _, err := prof.Bookmarks.Add("Temp", "https://a.test/book/"); err != nil {
		t.Fatal(err)
	}
	if err := prof.Close(); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("ephemeral profile left files on disk: %v", names)
	}
	t.Logf("ephemeral profile dir after close: %d files", len(entries))
}

func TestClearSiteDataScopedToSingleOrigin(t *testing.T) {
	// P08.11 & P08.17: Clearing origin A preserves origin B.
	dir := t.TempDir()
	prof, err := OpenProfile(ProfileConfig{ID: 1, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	originA := mustOrigin(t, "https://a.test/")
	originB := mustOrigin(t, "https://b.test/")
	pkA, _ := prof.PersistentKey(originA)
	pkB, _ := prof.PersistentKey(originB)
	skA, _ := prof.SessionKey(1, originA)
	skB, _ := prof.SessionKey(2, originB)

	_ = prof.Storage.SetLocal(pkA, "theme", "blue")
	_ = prof.Storage.SetLocal(pkB, "theme", "amber")
	_ = prof.Storage.SetSession(skA, "draft", "a-draft")
	_ = prof.Storage.SetSession(skB, "draft", "b-draft")
	prof.Cookies.SetFromHeader(mustURL(t, "https://a.test/"), []string{"a=1; Secure; Max-Age=3600"}, time.Now())
	prof.Cookies.SetFromHeader(mustURL(t, "https://b.test/"), []string{"b=2; Secure; Max-Age=3600"}, time.Now())

	var clearedCache []policy.PersistentKey
	if err := prof.ClearSiteData(originA, func(pk policy.PersistentKey) {
		clearedCache = append(clearedCache, pk)
	}); err != nil {
		t.Fatal(err)
	}

	if _, ok := prof.Storage.GetLocal(pkA, "theme"); ok {
		t.Fatal("origin A localStorage not cleared")
	}
	if _, ok := prof.Storage.GetSession(skA, "draft"); ok {
		t.Fatal("origin A sessionStorage not cleared")
	}
	if hdr := prof.Cookies.CookieHeader(mustURL(t, "https://a.test/"), nil, "GET", true, time.Now()); hdr != "" {
		t.Fatalf("origin A cookies not cleared: %q", hdr)
	}

	// Origin B must remain intact.
	if got, ok := prof.Storage.GetLocal(pkB, "theme"); !ok || got != "amber" {
		t.Fatalf("origin B localStorage affected: (%q, %v)", got, ok)
	}
	if got, ok := prof.Storage.GetSession(skB, "draft"); !ok || got != "b-draft" {
		t.Fatalf("origin B sessionStorage affected: (%q, %v)", got, ok)
	}
	if hdr := prof.Cookies.CookieHeader(mustURL(t, "https://b.test/"), nil, "GET", true, time.Now()); hdr != "b=2" {
		t.Fatalf("origin B cookies affected: %q", hdr)
	}
	if len(clearedCache) != 1 || clearedCache[0] != pkA {
		t.Fatalf("expected cache clear only for origin A, got %v", clearedCache)
	}
}

func TestBookmarksPersistenceCredentialsAndDelete(t *testing.T) {
	// P08.06: Safe display text, credential stripping, delete surviving restart.
	dir := t.TempDir()
	s1, err := NewBookmarkStore(dir, false, nil)
	if err != nil {
		t.Fatal(err)
	}

	bm1, err := s1.Add("  Reader\x00\n\t<b>Safe</b>  ", "https://alice:secret@a.test/book/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bm1.URL, "alice") || strings.Contains(bm1.URL, "secret") {
		t.Fatalf("credentials leaked into stored bookmark URL: %q", bm1.URL)
	}
	if bm1.URL != "https://a.test/book/index.html" {
		t.Fatalf("unexpected sanitized URL: %q", bm1.URL)
	}
	if strings.ContainsAny(bm1.Title, "\x00\n\t") || bm1.Title != "Reader <b>Safe</b>" {
		t.Fatalf("unexpected sanitized title: %q", bm1.Title)
	}

	bm2, err := s1.Add("Notes", "https://a.test/notes/index.html")
	if err != nil {
		t.Fatal(err)
	}

	// Reject non-http(s) bookmark URLs.
	if _, err := s1.Add("Evil", "javascript:alert(1)"); !errors.Is(err, ErrInvalidBookmarkURL) {
		t.Fatalf("expected ErrInvalidBookmarkURL for javascript:, got %v", err)
	}

	// Delete bm1 and restart store.
	deleted, err := s1.Delete(bm1.ID)
	if err != nil || !deleted {
		t.Fatalf("Delete(%s) = (%v, %v)", bm1.ID, deleted, err)
	}

	// Verify file on disk has no credentials and no deleted bookmark.
	raw, err := os.ReadFile(filepath.Join(dir, bookmarksSnapshotFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "alice") {
		t.Fatalf("credentials found in persisted bookmarks.json")
	}

	s2, err := NewBookmarkStore(dir, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	list := s2.List()
	if len(list) != 1 || list[0].ID != bm2.ID || list[0].URL != "https://a.test/notes/index.html" {
		t.Fatalf("unexpected bookmarks after restart: %+v", list)
	}
}

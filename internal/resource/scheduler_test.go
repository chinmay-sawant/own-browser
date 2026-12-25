package resource

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type funcFetcher func(ctx context.Context, target *url.URL, kind Kind, maxBytes int64) (AssetResponse, error)

func (f funcFetcher) FetchAsset(ctx context.Context, target *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
	return f(ctx, target, kind, maxBytes)
}

func TestSchedulerCoalescing(t *testing.T) {
	// P03.03: compatible duplicate RequestKeys coalesce into one fetch.
	var calls atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{})

	s := NewScheduler(funcFetcher(func(ctx context.Context, u *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return AssetResponse{URL: u, Status: 200, MIME: "image/png", Body: []byte("PNG")}, nil
	}), SchedulerConfig{})

	u := target(t, "https://a.test/assets/tile.png")
	key := RequestKey{URL: u.String(), Kind: KindImage, Policy: "default", Credentials: "omit"}
	out := make(chan Completion, 2)

	s.Fetch(t.Context(), 1, key, u, 1024, out)
	<-started
	s.Fetch(t.Context(), 1, key, u, 1024, out)
	close(release)

	c1 := <-out
	c2 := <-out
	s.Wait()

	if calls.Load() != 1 {
		t.Fatalf("transport calls = %d, want 1", calls.Load())
	}
	if c1.Err != nil || c2.Err != nil || string(c1.Response.Body) != "PNG" || string(c2.Response.Body) != "PNG" {
		t.Fatalf("unexpected completions: %+v %+v", c1, c2)
	}
	if c1.Generation != 1 || c2.Generation != 1 {
		t.Fatalf("unexpected generations: %d, %d", c1.Generation, c2.Generation)
	}
}

func TestSchedulerSlowImageCannotStarveStylesheet(t *testing.T) {
	// P03.04: separate stylesheet and media lanes prevent starvation.
	blockImages := make(chan struct{})
	imagesStarted := make(chan struct{}, 2)

	s := NewScheduler(funcFetcher(func(ctx context.Context, u *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
		if kind == KindImage {
			imagesStarted <- struct{}{}
			select {
			case <-blockImages:
				return AssetResponse{URL: u, Status: 200, MIME: "image/png", Body: []byte("img")}, nil
			case <-ctx.Done():
				return AssetResponse{}, ctx.Err()
			}
		}
		return AssetResponse{URL: u, Status: 200, MIME: "text/css", Body: []byte("#label{color:blue}")}, nil
	}), SchedulerConfig{StyleConcurrency: 2, MediaConcurrency: 2})

	imgOut := make(chan Completion, 2)
	for _, path := range []string{"/a.png", "/b.png"} {
		u := target(t, "https://a.test"+path)
		s.Fetch(t.Context(), 1, RequestKey{URL: u.String(), Kind: KindImage}, u, 1024, imgOut)
	}
	<-imagesStarted
	<-imagesStarted

	// All media lane slots are now occupied. A stylesheet must still finish immediately.
	cssOut := make(chan Completion, 1)
	cssURL := target(t, "https://a.test/style.css")
	s.Fetch(t.Context(), 1, RequestKey{URL: cssURL.String(), Kind: KindStylesheet}, cssURL, 1024, cssOut)

	comp := <-cssOut
	if comp.Err != nil || string(comp.Response.Body) != "#label{color:blue}" {
		t.Fatalf("stylesheet blocked or failed: %+v", comp)
	}

	close(blockImages)
	<-imgOut
	<-imgOut
	s.Wait()
}

func TestSchedulerPartialReadNotCached(t *testing.T) {
	// P03.15: failed/partial read is never cached in the scheduler.
	var attempt atomic.Int32
	c := NewClientWithTransport(fixture(func(req *http.Request) (*http.Response, error) {
		if attempt.Add(1) == 1 {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"image/png"}},
				Body:       ioNopCloserPartial([]byte("partial-png"), errors.New("broken pipe")),
				Request:    req,
			}, nil
		}
		return reply(req, 200, http.Header{"Content-Type": {"image/png"}}, "FULL-PNG"), nil
	}))

	s := NewScheduler(c, SchedulerConfig{})
	u := target(t, "https://a.test/tile.png")
	key := RequestKey{URL: u.String(), Kind: KindImage}
	out := make(chan Completion, 1)

	s.Fetch(t.Context(), 1, key, u, 1024, out)
	first := <-out
	s.Wait()
	if first.Err == nil {
		t.Fatal("expected error on partial read")
	}
	if _, cached := s.Cached(key); cached {
		t.Fatal("partial/failed response was cached")
	}

	// Second attempt must retry and succeed.
	s.Fetch(t.Context(), 2, key, u, 1024, out)
	second := <-out
	s.Wait()
	if second.Err != nil || string(second.Response.Body) != "FULL-PNG" {
		t.Fatalf("second attempt = %+v", second)
	}
	if _, cached := s.Cached(key); !cached {
		t.Fatal("successful response should be cached")
	}
}

type nopCloserReader struct {
	r *partialErrReader
}

func (n nopCloserReader) Read(p []byte) (int, error) { return n.r.Read(p) }
func (n nopCloserReader) Close() error               { return nil }

func ioNopCloserPartial(data []byte, err error) nopCloserReader {
	return nopCloserReader{r: &partialErrReader{data: data, err: err}}
}

func TestSchedulerCancelDuplicateConsumer(t *testing.T) {
	// P03.16: cancelling one duplicate consumer while a sibling waits lets the
	// underlying request finish and deliver to the remaining consumer exactly once.
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	s := NewScheduler(funcFetcher(func(ctx context.Context, u *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
		calls.Add(1)
		close(started)
		select {
		case <-release:
			return AssetResponse{URL: u, Status: 200, MIME: "image/png", Body: []byte("GREEN")}, nil
		case <-ctx.Done():
			return AssetResponse{}, ctx.Err()
		}
	}), SchedulerConfig{})

	u := target(t, "https://a.test/assets/tile.png")
	key := RequestKey{URL: u.String(), Kind: KindImage}

	ctx1, cancel1 := context.WithCancel(t.Context())
	out1 := make(chan Completion, 2)
	out2 := make(chan Completion, 2)

	s.Fetch(ctx1, 1, key, u, 1024, out1)
	<-started
	s.Fetch(t.Context(), 1, key, u, 1024, out2)

	cancel1()
	close(release)

	got := <-out2
	s.Wait()

	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
	if got.Err != nil || string(got.Response.Body) != "GREEN" {
		t.Fatalf("remaining consumer got %+v", got)
	}
	if len(out2) != 0 {
		t.Fatalf("remaining consumer received duplicate completions: %d", len(out2)+1)
	}
}

func TestSchedulerCancelFinalConsumerDrainsAndReleasesBudget(t *testing.T) {
	// P03.17: cancelling the final consumer cancels transport, drains work, and returns budget to 0.
	started := make(chan struct{})
	transportCanceled := make(chan struct{})

	budget := NewBudget(4096)
	s := NewScheduler(funcFetcher(func(ctx context.Context, u *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
		close(started)
		<-ctx.Done()
		close(transportCanceled)
		return AssetResponse{}, ctx.Err()
	}), SchedulerConfig{Budget: budget})

	u := target(t, "https://a.test/slow.png")
	key := RequestKey{URL: u.String(), Kind: KindImage}
	ctx, cancel := context.WithCancel(t.Context())
	out := make(chan Completion, 1)

	s.Fetch(ctx, 1, key, u, 1024, out)
	<-started
	if budget.Reserved() != 1024 {
		t.Fatalf("reserved = %d, want 1024", budget.Reserved())
	}

	cancel()
	<-transportCanceled
	s.Wait()

	if budget.Reserved() != 0 || budget.Used() != 0 || budget.Remaining() != 4096 {
		t.Fatalf("budget not restored: reserved=%d used=%d remaining=%d", budget.Reserved(), budget.Used(), budget.Remaining())
	}
	if _, cached := s.Cached(key); cached {
		t.Fatal("cancelled request should not be cached")
	}
}

func TestSchedulerBudgetExceeded(t *testing.T) {
	budget := NewBudget(100)
	s := NewScheduler(funcFetcher(func(ctx context.Context, u *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
		t.Fatal("fetcher should not be invoked when budget is exceeded")
		return AssetResponse{}, nil
	}), SchedulerConfig{Budget: budget})

	u := target(t, "https://a.test/big.png")
	out := make(chan Completion, 1)
	s.Fetch(t.Context(), 1, RequestKey{URL: u.String(), Kind: KindImage}, u, 200, out)
	comp := <-out
	s.Wait()
	if !errors.Is(comp.Err, ErrBudgetExceeded) {
		t.Fatalf("err = %v, want ErrBudgetExceeded", comp.Err)
	}
	if budget.Reserved() != 0 {
		t.Fatalf("reserved = %d, want 0", budget.Reserved())
	}
}

func TestSchedulerDistinctBaseURLsSameRelativeName(t *testing.T) {
	// P03.18: same relative image name on two different base URLs gets distinct bytes.
	var mu sync.Mutex
	var requested []string

	s := NewScheduler(funcFetcher(func(ctx context.Context, u *url.URL, kind Kind, maxBytes int64) (AssetResponse, error) {
		mu.Lock()
		requested = append(requested, u.String())
		mu.Unlock()
		if strings.Contains(u.Path, "/one/") {
			return AssetResponse{URL: u, Status: 200, MIME: "image/png", Body: []byte("GREEN")}, nil
		}
		return AssetResponse{URL: u, Status: 200, MIME: "image/png", Body: []byte("BLUE")}, nil
	}), SchedulerConfig{})

	d1 := DiscoverHTML(`<img src="tile.png">`, target(t, "https://a.test/one/index.html"))
	d2 := DiscoverHTML(`<img src="tile.png">`, target(t, "https://a.test/two/index.html"))

	out1 := make(chan Completion, 1)
	out2 := make(chan Completion, 1)
	s.Fetch(t.Context(), 1, RequestKey{URL: d1.Images[0].URL.String(), Kind: KindImage}, d1.Images[0].URL, 1024, out1)
	s.Fetch(t.Context(), 2, RequestKey{URL: d2.Images[0].URL.String(), Kind: KindImage}, d2.Images[0].URL, 1024, out2)

	c1 := <-out1
	c2 := <-out2
	s.Wait()

	if len(requested) != 2 {
		t.Fatalf("requested = %v, want 2 distinct requests", requested)
	}
	if string(c1.Response.Body) != "GREEN" || string(c2.Response.Body) != "BLUE" {
		t.Fatalf("bodies = %q, %q", c1.Response.Body, c2.Response.Body)
	}
}

func TestStylesheetSlotsOrderingImportsAndFailure(t *testing.T) {
	// P03.07: reversed arrival order still assembles in document order;
	// @import expands at its import site; failed slot between working sheets is omitted.
	u1 := target(t, "https://a.test/assets/first.css")
	u2 := target(t, "https://a.test/assets/broken.css")
	u3 := target(t, "https://a.test/assets/second.css")

	slots := NewStylesheetSlots([]StyleSlotSpec{
		{Order: 0, Href: "first.css", URL: u1},
		{Order: 1, Href: "broken.css", URL: u2},
		{Order: 2, Inline: true, CSS: "#inline { margin: 0; }"},
		{Order: 3, Href: "second.css", URL: u3},
	})

	if slots.Pending() != 3 {
		t.Fatalf("pending = %d, want 3", slots.Pending())
	}

	// Complete second.css FIRST (reversed order).
	if _, err := slots.Complete(3, u3, "#label { color: #175cd3; }"); err != nil {
		t.Fatal(err)
	}
	// Fail middle slot.
	slots.Fail(1)
	// Complete first.css with an @import.
	baseURL := target(t, "https://a.test/theme/base.css")
	imports, err := slots.Complete(0, baseURL, "@import \"parts/type.css\";\n#label { color: #b42318; }")
	if err != nil || len(imports) != 1 {
		t.Fatalf("complete first.css: imports=%+v err=%v", imports, err)
	}
	if slots.Pending() != 1 {
		t.Fatalf("pending = %d, want 1 (imported child)", slots.Pending())
	}
	if _, err := slots.Complete(imports[0].ID, imports[0].URL, "body { font-family: Reader; }"); err != nil {
		t.Fatal(err)
	}
	if slots.Pending() != 0 {
		t.Fatalf("pending = %d, want 0", slots.Pending())
	}

	assembled := slots.Assemble()
	idxType := strings.Index(assembled, "font-family: Reader")
	idxRed := strings.Index(assembled, "#b42318")
	idxInline := strings.Index(assembled, "#inline")
	idxBlue := strings.Index(assembled, "#175cd3")
	if !(0 <= idxType && idxType < idxRed && idxRed < idxInline && idxInline < idxBlue) {
		t.Fatalf("wrong cascade order:\n%s", assembled)
	}
	if strings.Contains(assembled, "@import") {
		t.Fatalf("@import directive remained in assembled CSS:\n%s", assembled)
	}
}

// Many queued images must not be rejected just because their combined
// worst-case size exceeds the document budget; only requests in flight hold a
// reservation and the rest wait for it.
func TestSchedulerManyImagesShareSmallBudget(t *testing.T) {
	const n, maxBytes = 12, 1000
	budget := NewBudget(2500)
	s := NewScheduler(funcFetcher(func(ctx context.Context, u *url.URL, kind Kind, mb int64) (AssetResponse, error) {
		return AssetResponse{URL: u, Status: 200, MIME: "image/png", Body: []byte("x")}, nil
	}), SchedulerConfig{Budget: budget, MediaConcurrency: 4})
	out := make(chan Completion, n)
	for i := range n {
		u := target(t, "https://a.test/"+strings.Repeat("i", i+1)+".png")
		s.Fetch(t.Context(), 1, RequestKey{URL: u.String(), Kind: KindImage}, u, maxBytes, out)
	}
	for range n {
		if c := <-out; c.Err != nil {
			t.Fatalf("image rejected: %v", c.Err)
		}
	}
	s.Wait()
	if budget.Reserved() != 0 {
		t.Fatalf("reserved = %d", budget.Reserved())
	}
}

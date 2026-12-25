package resource

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	defaultStyleConcurrency = 4
	defaultMediaConcurrency = 4
)

// RequestKey uniquely identifies a coalescable subresource request within a navigation.
type RequestKey struct {
	URL         string
	Kind        Kind
	Policy      string
	Credentials string
}

// Budget tracks thread-safe per-document byte reservations and settled usage.
type Budget struct {
	mu       sync.Mutex
	limit    int64
	reserved int64
	used     int64
}

// NewBudget creates a byte budget capped at limit bytes.
func NewBudget(limit int64) *Budget {
	if limit < 0 {
		limit = 0
	}
	return &Budget{limit: limit}
}

// Fits reports whether n bytes could ever be reserved given settled usage.
func (b *Budget) Fits(n int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return n >= 0 && b.used+n <= b.limit
}

// Reserve attempts to reserve n bytes against the remaining budget.
func (b *Budget) Reserve(n int64) bool {
	if n < 0 {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used+b.reserved+n > b.limit {
		return false
	}
	b.reserved += n
	return true
}

// Settle releases a prior reservation and charges actual bytes used.
// Pass actual=0 on error or cancellation to return the full reservation.
func (b *Budget) Settle(reserved, actual int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if reserved > 0 {
		b.reserved -= reserved
		if b.reserved < 0 {
			b.reserved = 0
		}
	}
	if actual > 0 {
		b.used += actual
	}
}

// Release returns n reserved bytes without charging any usage.
func (b *Budget) Release(n int64) {
	b.Settle(n, 0)
}

// Reserved returns the currently reserved byte count.
func (b *Budget) Reserved() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reserved
}

// Used returns the settled byte count.
func (b *Budget) Used() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

// Remaining returns the unallocated byte capacity.
func (b *Budget) Remaining() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.limit - b.used - b.reserved
	if rem < 0 {
		return 0
	}
	return rem
}

// AssetFetcher fetches a single bounded subresource. *Client implements this interface.
type AssetFetcher interface {
	FetchAsset(ctx context.Context, target *url.URL, kind Kind, maxBytes int64) (AssetResponse, error)
}

// Completion delivers the result of a scheduled subresource fetch to its owning loop.
type Completion struct {
	Generation uint64
	Key        RequestKey
	Response   AssetResponse
	Err        error
	FromCache  bool
}

// SchedulerConfig configures lanes and byte budgeting for a Scheduler.
type SchedulerConfig struct {
	// Wake signals the window after a completion has been enqueued.
	Wake             func()
	StyleConcurrency int
	MediaConcurrency int
	Budget           *Budget
}

// Scheduler coalesces duplicate subresource requests, isolates stylesheet and
// media concurrency lanes, and delivers generation-tagged completions.
type Scheduler struct {
	wake      func()
	fetcher   AssetFetcher
	budget    *Budget
	styleLane chan struct{}
	mediaLane chan struct{}

	mu        sync.Mutex
	inflight  map[RequestKey]*flight
	completed map[RequestKey]AssetResponse
	wg        sync.WaitGroup
}

type consumer struct {
	ctx        context.Context
	generation uint64
	out        chan<- Completion
}

type flight struct {
	key       RequestKey
	target    *url.URL
	maxBytes  int64
	reserved  int64
	cancel    context.CancelFunc
	done      chan struct{}
	consumers map[*consumer]struct{}
}

// NewScheduler constructs a Scheduler backed by fetcher.
func NewScheduler(fetcher AssetFetcher, cfg SchedulerConfig) *Scheduler {
	styleConc := cfg.StyleConcurrency
	if styleConc <= 0 {
		styleConc = defaultStyleConcurrency
	}
	mediaConc := cfg.MediaConcurrency
	if mediaConc <= 0 {
		mediaConc = defaultMediaConcurrency
	}
	return &Scheduler{
		wake:      cfg.Wake,
		fetcher:   fetcher,
		budget:    cfg.Budget,
		styleLane: make(chan struct{}, styleConc),
		mediaLane: make(chan struct{}, mediaConc),
		inflight:  make(map[RequestKey]*flight),
		completed: make(map[RequestKey]AssetResponse),
	}
}

// Fetch schedules or coalesces a subresource request and delivers its
// Completion to out unless ctx is cancelled first.
func (s *Scheduler) Fetch(ctx context.Context, generation uint64, key RequestKey, target *url.URL, maxBytes int64, out chan<- Completion) {
	if ctx.Err() != nil {
		return
	}

	s.mu.Lock()
	if resp, ok := s.completed[key]; ok {
		s.mu.Unlock()
		s.deliver(ctx, out, Completion{
			Generation: generation,
			Key:        key,
			Response:   resp,
			FromCache:  true,
		})
		return
	}

	c := &consumer{ctx: ctx, generation: generation, out: out}
	if f, ok := s.inflight[key]; ok {
		f.consumers[c] = struct{}{}
		s.mu.Unlock()
		s.watchConsumer(f, c)
		return
	}

	// The reservation is taken when the flight reaches the front of its lane,
	// so queued requests do not hold their worst-case size and starve later
	// requests of a different kind. Requests that can never fit fail now.
	if s.budget != nil && !s.budget.Fits(maxBytes) {
		s.mu.Unlock()
		s.deliver(ctx, out, Completion{
			Generation: generation,
			Key:        key,
			Err:        ErrBudgetExceeded,
		})
		return
	}
	var reserved int64

	flightCtx, cancel := context.WithCancel(context.Background())
	f := &flight{
		key:       key,
		target:    target,
		maxBytes:  maxBytes,
		reserved:  reserved,
		cancel:    cancel,
		done:      make(chan struct{}),
		consumers: map[*consumer]struct{}{c: {}},
	}
	s.inflight[key] = f
	s.wg.Add(1)
	s.mu.Unlock()

	s.watchConsumer(f, c)
	go s.runFlight(flightCtx, f)
}

// Cached reports whether a successful response for key is cached.
func (s *Scheduler) Cached(key RequestKey) (AssetResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resp, ok := s.completed[key]
	return resp, ok
}

// Wait blocks until all in-flight requests, watchers, and deliveries finish.
func (s *Scheduler) Wait() {
	s.wg.Wait()
}

func (s *Scheduler) laneFor(kind Kind) chan struct{} {
	if kind == KindStylesheet || kind == KindDocument {
		return s.styleLane
	}
	return s.mediaLane
}

func (s *Scheduler) watchConsumer(f *flight, c *consumer) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case <-f.done:
			return
		case <-c.ctx.Done():
		}
		s.mu.Lock()
		delete(f.consumers, c)
		last := len(f.consumers) == 0
		if last && s.inflight[f.key] == f {
			delete(s.inflight, f.key)
		}
		s.mu.Unlock()
		if last {
			f.cancel()
		}
	}()
}

func (s *Scheduler) runFlight(flightCtx context.Context, f *flight) {
	defer s.wg.Done()
	defer f.cancel()

	var (
		resp AssetResponse
		err  error
	)

	lane := s.laneFor(f.key.Kind)
	select {
	case lane <- struct{}{}:
		if err = s.reserve(flightCtx, f); err == nil {
			resp, err = s.fetch(flightCtx, f)
		}
		<-lane
	case <-flightCtx.Done():
		err = flightCtx.Err()
	}

	// If all consumers cancelled the flight, treat it as cancelled so nothing
	// is cached and the full byte reservation is returned.
	if err == nil && flightCtx.Err() != nil {
		err = flightCtx.Err()
	}

	if s.budget != nil {
		if err == nil {
			s.budget.Settle(f.reserved, int64(len(resp.Body)))
		} else {
			s.budget.Settle(f.reserved, 0)
		}
	}

	s.mu.Lock()
	if s.inflight[f.key] == f {
		delete(s.inflight, f.key)
	}
	if err == nil {
		s.completed[f.key] = resp
	}
	consumers := slices.Collect(maps.Keys(f.consumers))
	clear(f.consumers)
	close(f.done)
	s.mu.Unlock()

	for _, c := range consumers {
		s.deliver(c.ctx, c.out, Completion{
			Generation: c.generation,
			Key:        f.key,
			Response:   resp,
			Err:        err,
		})
	}
}

func (s *Scheduler) fetch(ctx context.Context, f *flight) (resp AssetResponse, err error) {
	defer Recover("asset", &err)
	return s.fetcher.FetchAsset(ctx, f.target, f.key.Kind, f.maxBytes)
}

// reserve takes the flight's worst-case byte reservation. While other flights
// hold reservations the budget may free up, so wait for them; fail only when
// the request cannot fit even with nothing else in flight.
func (s *Scheduler) reserve(ctx context.Context, f *flight) error {
	if s.budget == nil {
		return nil
	}
	for {
		if s.budget.Reserve(f.maxBytes) {
			f.reserved = f.maxBytes
			return nil
		}
		if s.budget.Reserved() == 0 {
			return ErrBudgetExceeded
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (s *Scheduler) deliver(ctx context.Context, out chan<- Completion, comp Completion) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		select {
		case out <- comp:
			if s.wake != nil {
				s.wake()
			}
		case <-ctx.Done():
		}
	}()
}

// ImportSlot identifies a child stylesheet slot created for a CSS @import rule.
type ImportSlot struct {
	ID    int
	URL   *url.URL
	Depth int
}

type slotState uint8

const (
	slotPending slotState = iota
	slotComplete
	slotFailed
)

type importSite struct {
	start int
	end   int
	child *styleSlot
}

type styleSlot struct {
	id        int
	depth     int
	state     slotState
	css       string
	ancestors []string
	imports   []importSite
}

// StylesheetSlots preserves document-order stylesheet assembly regardless of
// network completion order, expanding @import children at their import site.
type StylesheetSlots struct {
	mu    sync.Mutex
	roots []*styleSlot
	byID  map[int]*styleSlot
	next  int
}

// NewStylesheetSlots allocates slots for the discovered stylesheets in document order.
func NewStylesheetSlots(specs []StyleSlotSpec) *StylesheetSlots {
	s := &StylesheetSlots{
		roots: make([]*styleSlot, 0, len(specs)),
		byID:  make(map[int]*styleSlot, len(specs)),
	}
	for _, spec := range specs {
		slot := &styleSlot{
			id:    s.next,
			depth: 0,
		}
		s.next++
		if spec.Inline {
			slot.state = slotComplete
			slot.css = spec.CSS
		} else {
			slot.state = slotPending
			if spec.URL != nil {
				slot.ancestors = []string{spec.URL.String()}
			}
		}
		s.roots = append(s.roots, slot)
		s.byID[slot.id] = slot
	}
	return s
}

// Complete populates slot id with its fetched CSS and final URL, allocating
// child ImportSlots for any @import directives while enforcing cycle and depth limits.
func (s *StylesheetSlots) Complete(id int, finalURL *url.URL, css string) ([]ImportSlot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	slot, ok := s.byID[id]
	if !ok {
		return nil, fmt.Errorf("unknown stylesheet slot %d", id)
	}

	ancestors := slices.Clone(slot.ancestors)
	if finalURL != nil {
		finalStr := finalURL.String()
		if !slices.Contains(ancestors, finalStr) {
			ancestors = append(ancestors, finalStr)
		}
	}

	info := ParseCSS(css, finalURL)
	for _, imp := range info.Imports {
		if imp.URL == nil {
			continue
		}
		targetStr := imp.URL.String()
		if idx := slices.Index(ancestors, targetStr); idx >= 0 {
			slot.state = slotFailed
			chain := append(slices.Clone(ancestors[idx:]), targetStr)
			return nil, fmt.Errorf("%w: %s", ErrImportCycle, strings.Join(chain, " -> "))
		}
		if slot.depth+1 > MaxImportDepth {
			slot.state = slotFailed
			return nil, fmt.Errorf("%w: depth %d at %s", ErrImportDepth, slot.depth+1, imp.URL.Path)
		}
	}

	var children []ImportSlot
	sites := make([]importSite, 0, len(info.Imports))
	for _, imp := range info.Imports {
		if imp.URL == nil {
			sites = append(sites, importSite{start: imp.Start, end: imp.End})
			continue
		}
		child := &styleSlot{
			id:        s.next,
			depth:     slot.depth + 1,
			state:     slotPending,
			ancestors: append(slices.Clone(ancestors), imp.URL.String()),
		}
		s.next++
		s.byID[child.id] = child
		sites = append(sites, importSite{start: imp.Start, end: imp.End, child: child})
		children = append(children, ImportSlot{
			ID:    child.id,
			URL:   imp.URL,
			Depth: child.depth,
		})
	}

	slot.ancestors = ancestors
	slot.css = css
	slot.imports = sites
	slot.state = slotComplete
	return children, nil
}

// Fail marks slot id as failed so Assemble omits it cleanly.
func (s *StylesheetSlots) Fail(id int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slot, ok := s.byID[id]; ok {
		slot.state = slotFailed
	}
}

// Pending returns the number of slots (including @import children) still awaiting completion.
func (s *StylesheetSlots) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, slot := range s.byID {
		if slot.state == slotPending {
			n++
		}
	}
	return n
}

// Assemble emits all completed stylesheets in exact document order, with
// @import children expanded at their import site and failed/pending slots omitted.
func (s *StylesheetSlots) Assemble() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	for _, root := range s.roots {
		assembleSlot(&b, root)
	}
	return b.String()
}

func assembleSlot(b *strings.Builder, slot *styleSlot) {
	if slot == nil || slot.state != slotComplete {
		return
	}
	if b.Len() > 0 {
		b.WriteByte('\n')
	}
	if len(slot.imports) == 0 {
		b.WriteString(slot.css)
		return
	}
	pos := 0
	for _, site := range slot.imports {
		if site.start > pos {
			b.WriteString(slot.css[pos:site.start])
		}
		if site.child != nil && site.child.state == slotComplete {
			assembleSlot(b, site.child)
		}
		pos = site.end
	}
	if pos < len(slot.css) {
		b.WriteString(slot.css[pos:])
	}
}

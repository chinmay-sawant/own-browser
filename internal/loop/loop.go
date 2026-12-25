// Package loop provides the single-owner document event loop, monotonic
// timer and animation-frame schedulers, and DOM event dispatcher.
package loop

import (
	"container/heap"
	"errors"
	"sync"
	"time"
)

// ErrMicrotaskLimit is reported via Loop.OnError if DrainMicrotasks hits its
// safety cap while draining recursive microtasks.
var ErrMicrotaskLimit = errors.New("loop: microtask drain limit exceeded")

const (
	defaultMaxMicrotasks = 100_000
	maxActivationHistory = 1024
)

// Clock supplies monotonic-style timestamps for timer and frame scheduling.
type Clock interface {
	Now() time.Time
}

// RealClock delegates to time.Now.
type RealClock struct{}

// Now returns the current wall/monotonic time from the standard library.
func (RealClock) Now() time.Time {
	return time.Now()
}

// FakeClock is a deterministic, concurrency-safe monotonic clock for tests.
type FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewFakeClock creates a FakeClock initialized to start.
func NewFakeClock(start time.Time) *FakeClock {
	return &FakeClock{now: start}
}

// Now returns the current fake time.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward by d. Negative durations are ignored to
// preserve monotonicity.
func (c *FakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d > 0 {
		c.now = c.now.Add(d)
	}
	return c.now
}

// TimerID uniquely identifies a scheduled timeout or interval within a Loop.
type TimerID uint64

// FrameID uniquely identifies a requestAnimationFrame callback within a Loop.
type FrameID uint64

type timerEntry struct {
	id       TimerID
	seq      uint64
	deadline time.Time
	interval time.Duration
	periodic bool
	fn       func()
	index    int // position in timerHeap; -1 when not in heap
}

type timerHeap []*timerEntry

func (h timerHeap) Len() int { return len(h) }

func (h timerHeap) Less(i, j int) bool {
	if !h[i].deadline.Equal(h[j].deadline) {
		return h[i].deadline.Before(h[j].deadline)
	}
	return h[i].seq < h[j].seq
}

func (h timerHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}

func (h *timerHeap) Push(x any) {
	e := x.(*timerEntry)
	e.index = len(*h)
	*h = append(*h, e)
}

func (h *timerHeap) Pop() any {
	old := *h
	n := len(old)
	e := old[n-1]
	old[n-1] = nil
	e.index = -1
	*h = old[:n-1]
	return e
}

type frameQueue struct {
	order []FrameID
	live  map[FrameID]func(time.Time)
}

func newFrameQueue() frameQueue {
	return frameQueue{
		live: make(map[FrameID]func(time.Time)),
	}
}

type postedTask struct {
	gen uint64
	fn  func()
}

// ActivationGuard deduplicates physical input activations so pointer-up and
// default button activation sharing the same physical activation ID fire once.
type ActivationGuard struct {
	seen  map[uint64]struct{}
	order []uint64
}

// NewActivationGuard constructs an empty ActivationGuard.
func NewActivationGuard() *ActivationGuard {
	return &ActivationGuard{
		seen: make(map[uint64]struct{}),
	}
}

// Record records a physical activation ID. It returns true the first time a
// non-zero ID is observed, and false if it was already recorded (or is zero).
func (g *ActivationGuard) Record(id uint64) bool {
	if id == 0 {
		return false
	}
	if g.seen == nil {
		g.seen = make(map[uint64]struct{})
	}
	if _, exists := g.seen[id]; exists {
		return false
	}
	if len(g.order) >= maxActivationHistory {
		oldest := g.order[0]
		copy(g.order, g.order[1:])
		g.order = g.order[:len(g.order)-1]
		delete(g.seen, oldest)
	}
	g.seen[id] = struct{}{}
	g.order = append(g.order, id)
	return true
}

// Has reports whether id has already been recorded.
func (g *ActivationGuard) Has(id uint64) bool {
	if id == 0 || g.seen == nil {
		return false
	}
	_, ok := g.seen[id]
	return ok
}

// Reset clears all recorded activation IDs.
func (g *ActivationGuard) Reset() {
	clear(g.seen)
	g.order = g.order[:0]
}

// Loop is a single-owner document event loop managing microtasks, monotonic
// timers, animation frame callbacks, and generation-scoped worker completions.
//
// All methods except Post, Wake, Generation, and Disposed must be called from
// the owning goroutine.
type Loop struct {
	// OnError receives errors reported during event dispatch or loop execution.
	OnError func(error)

	// MaxMicrotasks caps recursive microtasks drained in a single DrainMicrotasks
	// call. Zero uses the default cap (100,000).
	MaxMicrotasks int

	clock     Clock
	startTime time.Time

	mu         sync.Mutex
	generation uint64
	disposed   bool
	posted     []postedTask
	wakeCh     chan struct{}

	nextTimerID TimerID
	nextSeq     uint64
	timers      timerHeap
	timerByID   map[TimerID]*timerEntry

	microtasks []func()

	nextFrameID FrameID
	frames      frameQueue

	activations ActivationGuard
}

// New creates a new Loop bound to generation gen and clock. If clock is nil,
// RealClock is used.
func New(gen uint64, clock Clock) *Loop {
	if clock == nil {
		clock = RealClock{}
	}
	return &Loop{
		clock:       clock,
		startTime:   clock.Now(),
		generation:  gen,
		wakeCh:      make(chan struct{}, 1),
		timerByID:   make(map[TimerID]*timerEntry),
		frames:      newFrameQueue(),
		activations: *NewActivationGuard(),
	}
}

// Clock returns the Loop's clock.
func (l *Loop) Clock() Clock {
	return l.clock
}

// StartTime returns the clock timestamp at which the current document
// generation started.
func (l *Loop) StartTime() time.Time {
	return l.startTime
}

// Elapsed returns the elapsed duration since StartTime for timestamp t.
func (l *Loop) Elapsed(t time.Time) time.Duration {
	return t.Sub(l.startTime)
}

// Generation returns the current document generation. Safe for concurrent use.
func (l *Loop) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Disposed reports whether the loop has been disposed. Safe for concurrent use.
func (l *Loop) Disposed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.disposed
}

// ReportError delivers err to OnError if both are non-nil.
func (l *Loop) ReportError(err error) {
	if err != nil && l.OnError != nil {
		l.OnError(err)
	}
}

// RecordActivation records a physical activation ID for the current document
// generation, returning true only on the first observation of a non-zero ID.
func (l *Loop) RecordActivation(id uint64) bool {
	return l.activations.Record(id)
}

// Wake returns a channel that receives a signal when a background worker posts
// work for the current generation. Safe for concurrent use.
func (l *Loop) Wake() <-chan struct{} {
	return l.wakeCh
}

// Post enqueues fn from any goroutine for execution on the owning loop if gen
// matches the current active generation and the loop is not disposed. It
// returns true if accepted and wakes Wake(). Safe for concurrent use.
func (l *Loop) Post(gen uint64, fn func()) bool {
	if fn == nil {
		return false
	}
	l.mu.Lock()
	if l.disposed || gen != l.generation {
		l.mu.Unlock()
		return false
	}
	l.posted = append(l.posted, postedTask{gen: gen, fn: fn})
	l.mu.Unlock()

	select {
	case l.wakeCh <- struct{}{}:
	default:
	}
	return true
}

// DrainPosted executes all queued worker tasks matching the current active
// generation, draining microtasks after each task. Returns the number of tasks
// executed.
func (l *Loop) DrainPosted() int {
	l.mu.Lock()
	if l.disposed || len(l.posted) == 0 {
		l.posted = nil
		l.mu.Unlock()
		return 0
	}
	batch := l.posted
	l.posted = nil
	gen := l.generation
	l.mu.Unlock()

	ran := 0
	for _, task := range batch {
		if l.Disposed() || l.Generation() != gen || task.gen != gen {
			break
		}
		task.fn()
		l.DrainMicrotasks()
		ran++
	}
	return ran
}

// Dispose immediately tears down the current document's pending timers,
// microtasks, frame callbacks, posted worker completions, and activation state.
func (l *Loop) Dispose() {
	l.mu.Lock()
	l.disposed = true
	l.posted = nil
	l.mu.Unlock()

	l.clearQueues()
	l.drainWake()
}

// Reset transitions the loop to a new document generation, discarding all
// pending work from the previous generation and clearing disposal state.
func (l *Loop) Reset(newGen uint64) {
	l.mu.Lock()
	l.generation = newGen
	l.disposed = false
	l.posted = nil
	l.mu.Unlock()

	l.clearQueues()
	l.startTime = l.clock.Now()
	l.drainWake()
}

func (l *Loop) clearQueues() {
	for _, e := range l.timers {
		e.index = -1
	}
	l.timers = l.timers[:0]
	clear(l.timerByID)
	l.microtasks = l.microtasks[:0]
	l.frames.order = l.frames.order[:0]
	clear(l.frames.live)
	l.activations.Reset()
}

func (l *Loop) drainWake() {
	select {
	case <-l.wakeCh:
	default:
	}
}

// RunTask executes fn as a macrotask (unless disposed) and drains the
// microtask queue immediately afterward.
func (l *Loop) RunTask(fn func()) {
	if fn == nil || l.Disposed() {
		return
	}
	fn()
	l.DrainMicrotasks()
}

// QueueMicrotask schedules fn to run at the end of the current task.
func (l *Loop) QueueMicrotask(fn func()) {
	if fn == nil || l.Disposed() {
		return
	}
	l.microtasks = append(l.microtasks, fn)
}

// DrainMicrotasks executes queued microtasks in FIFO order until empty,
// including microtasks queued by other microtasks. Stops immediately if the
// loop is disposed or reset during draining.
func (l *Loop) DrainMicrotasks() int {
	if l.Disposed() || len(l.microtasks) == 0 {
		return 0
	}
	limit := l.MaxMicrotasks
	if limit <= 0 {
		limit = defaultMaxMicrotasks
	}
	gen := l.Generation()
	ran := 0
	for len(l.microtasks) > 0 {
		if l.Disposed() || l.Generation() != gen {
			break
		}
		if ran >= limit {
			l.microtasks = l.microtasks[:0]
			l.ReportError(ErrMicrotaskLimit)
			break
		}
		fn := l.microtasks[0]
		l.microtasks[0] = nil
		l.microtasks = l.microtasks[1:]
		fn()
		ran++
	}
	if len(l.microtasks) == 0 {
		l.microtasks = l.microtasks[:0]
	}
	return ran
}

// SetTimeout schedules fn to run after delay relative to clock.Now(). Zero or
// negative delays are clamped to 0 and never run synchronously during
// SetTimeout.
func (l *Loop) SetTimeout(delay time.Duration, fn func()) TimerID {
	return l.scheduleTimer(delay, false, fn)
}

// SetInterval schedules fn to run repeatedly every interval relative to
// clock.Now(). After a long pause, catch-up is bounded to a single firing per
// RunDue call.
func (l *Loop) SetInterval(interval time.Duration, fn func()) TimerID {
	return l.scheduleTimer(interval, true, fn)
}

func (l *Loop) scheduleTimer(delay time.Duration, periodic bool, fn func()) TimerID {
	if fn == nil || l.Disposed() {
		return 0
	}
	if delay < 0 {
		delay = 0
	}
	l.nextTimerID++
	l.nextSeq++
	id := l.nextTimerID
	entry := &timerEntry{
		id:       id,
		seq:      l.nextSeq,
		deadline: l.clock.Now().Add(delay),
		interval: delay,
		periodic: periodic,
		fn:       fn,
		index:    -1,
	}
	l.timerByID[id] = entry
	heap.Push(&l.timers, entry)
	return id
}

// ClearTimeout cancels a pending timeout. Safe to call with unknown or already
// fired IDs, or from inside a timer callback.
func (l *Loop) ClearTimeout(id TimerID) {
	l.clearTimer(id)
}

// ClearInterval cancels a pending interval. Safe to call from inside the
// interval's own callback.
func (l *Loop) ClearInterval(id TimerID) {
	l.clearTimer(id)
}

func (l *Loop) clearTimer(id TimerID) {
	entry, ok := l.timerByID[id]
	if !ok {
		return
	}
	delete(l.timerByID, id)
	if entry.index >= 0 {
		heap.Remove(&l.timers, entry.index)
	}
}

// NextDeadline returns the earliest pending timer deadline, or (zero, false)
// when no timers are scheduled.
func (l *Loop) NextDeadline() (time.Time, bool) {
	if len(l.timers) == 0 {
		return time.Time{}, false
	}
	return l.timers[0].deadline, true
}

// RunDue fires all timers whose deadline is at or before clock.Now() that were
// scheduled prior to this RunDue call. Microtasks are drained after each timer
// callback. Intervals fire at most once per RunDue call (bounded catch-up).
// Returns the number of timer callbacks executed.
func (l *Loop) RunDue() int {
	if l.Disposed() || len(l.timers) == 0 {
		return 0
	}
	now := l.clock.Now()
	gen := l.Generation()
	maxSeq := l.nextSeq
	ran := 0

	var deferred []*timerEntry
	defer func() {
		if l.Disposed() || l.Generation() != gen {
			return
		}
		for _, entry := range deferred {
			if _, stillLive := l.timerByID[entry.id]; stillLive && entry.index < 0 {
				heap.Push(&l.timers, entry)
			}
		}
	}()

	for len(l.timers) > 0 {
		if l.Disposed() || l.Generation() != gen {
			break
		}
		top := l.timers[0]
		if top.deadline.After(now) {
			break
		}
		entry := heap.Pop(&l.timers).(*timerEntry)
		if entry.seq > maxSeq {
			// Newly scheduled (or rescheduled interval) during this RunDue pass:
			// defer until the next RunDue call.
			deferred = append(deferred, entry)
			continue
		}
		if !entry.periodic {
			delete(l.timerByID, entry.id)
		}

		entry.fn()
		l.DrainMicrotasks()
		ran++

		if entry.periodic && !l.Disposed() && l.Generation() == gen {
			// Re-enqueue only if not cancelled during its own callback.
			if _, stillLive := l.timerByID[entry.id]; stillLive {
				l.nextSeq++
				entry.seq = l.nextSeq
				// Bounded catch-up: schedule relative to current clock rather
				// than replaying missed intervals.
				entry.deadline = l.clock.Now().Add(entry.interval)
				deferred = append(deferred, entry)
			}
		}
	}
	return ran
}

// RequestAnimationFrame registers fn to run on the next RunFrame call. It is
// never invoked synchronously during registration.
func (l *Loop) RequestAnimationFrame(fn func(time.Time)) FrameID {
	if fn == nil || l.Disposed() {
		return 0
	}
	l.nextFrameID++
	id := l.nextFrameID
	l.frames.order = append(l.frames.order, id)
	l.frames.live[id] = fn
	return id
}

// CancelAnimationFrame cancels a pending animation frame callback, including
// another callback queued for the same frame.
func (l *Loop) CancelAnimationFrame(id FrameID) {
	delete(l.frames.live, id)
}

// HasPendingFrames reports whether at least one live animation frame callback
// is queued.
func (l *Loop) HasPendingFrames() bool {
	return len(l.frames.live) > 0
}

// RunFrame snapshots the currently queued animation frame callbacks and invokes
// each live callback with the same frame timestamp (clock.Now()), draining
// microtasks after each callback. Callbacks queued during RunFrame are deferred
// to the next frame. Returns the number of callbacks invoked.
func (l *Loop) RunFrame() int {
	if l.Disposed() || len(l.frames.order) == 0 {
		return 0
	}
	now := l.clock.Now()
	gen := l.Generation()
	batch := l.frames.order
	l.frames.order = []FrameID{}

	ran := 0
	for _, id := range batch {
		if l.Disposed() || l.Generation() != gen {
			break
		}
		fn, ok := l.frames.live[id]
		if !ok {
			continue
		}
		delete(l.frames.live, id)
		fn(now)
		l.DrainMicrotasks()
		ran++
	}
	return ran
}

// Tick processes posted worker completions, queued microtasks, and due timers.
// Animation frames are invoked separately via RunFrame.
func (l *Loop) Tick() int {
	ran := l.DrainPosted()
	ran += l.DrainMicrotasks()
	ran += l.RunDue()
	return ran
}

// DispatchEvent dispatches ev through reg along path (root-to-target),
// forwarding listener errors to OnError, halting immediately if a listener
// disposes or resets the loop, and draining microtasks upon completion.
// Returns !ev.DefaultPrevented().
func (l *Loop) DispatchEvent(reg *ListenerRegistry, path []NodeID, ev *Event) bool {
	if reg == nil || ev == nil {
		return true
	}
	if l.Disposed() {
		return !ev.DefaultPrevented()
	}
	gen := l.Generation()
	notPrevented := reg.DispatchUntil(path, ev, l.ReportError, func() bool {
		return l.Disposed() || l.Generation() != gen
	})
	l.DrainMicrotasks()
	return notPrevented
}

package loop

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFrameQueueReentry(t *testing.T) {
	// P05.17: exact 0ms / 16ms / 32ms / 48ms table from plans/05-events.md.
	start := time.Unix(1000, 0).UTC()
	clk := NewFakeClock(start)
	l := New(1, clk)

	var (
		aFired int
		bFired int
		cFired int
		aTime  time.Duration
		cTime  time.Duration
		idB    FrameID
	)

	// 0 ms: Queue A and B; no callbacks run during registration.
	l.RequestAnimationFrame(func(ts time.Time) {
		aFired++
		aTime = l.Elapsed(ts)
		l.CancelAnimationFrame(idB)
		l.RequestAnimationFrame(func(tsC time.Time) {
			cFired++
			cTime = l.Elapsed(tsC)
		})
	})
	idB = l.RequestAnimationFrame(func(time.Time) {
		bFired++
	})

	if aFired != 0 || bFired != 0 || cFired != 0 {
		t.Fatalf("callbacks ran synchronously during registration: a=%d b=%d c=%d", aFired, bFired, cFired)
	}
	if !l.HasPendingFrames() {
		t.Fatal("expected pending frames after registration")
	}

	// 16 ms: A cancels B and queues C; only A fires.
	clk.Advance(16 * time.Millisecond)
	if ran := l.RunFrame(); ran != 1 {
		t.Fatalf("at 16ms: RunFrame ran %d callbacks, want 1", ran)
	}
	if aFired != 1 || bFired != 0 || cFired != 0 {
		t.Fatalf("at 16ms: got a=%d b=%d c=%d, want 1/0/0", aFired, bFired, cFired)
	}
	if aTime != 16*time.Millisecond {
		t.Fatalf("at 16ms: A saw elapsed %v, want 16ms", aTime)
	}
	if !l.HasPendingFrames() {
		t.Fatal("at 16ms: expected C to be queued for next frame")
	}

	// 32 ms: Advance again; C fires exactly once and sees 32 ms.
	clk.Advance(16 * time.Millisecond)
	if ran := l.RunFrame(); ran != 1 {
		t.Fatalf("at 32ms: RunFrame ran %d callbacks, want 1", ran)
	}
	if aFired != 1 || bFired != 0 || cFired != 1 {
		t.Fatalf("at 32ms: got a=%d b=%d c=%d, want 1/0/1", aFired, bFired, cFired)
	}
	if cTime != 32*time.Millisecond {
		t.Fatalf("at 32ms: C saw elapsed %v, want 32ms", cTime)
	}

	// 48 ms: No new work; no redraw requested by the queue.
	clk.Advance(16 * time.Millisecond)
	if l.HasPendingFrames() {
		t.Fatal("at 48ms: expected no pending frames")
	}
	if ran := l.RunFrame(); ran != 0 {
		t.Fatalf("at 48ms: RunFrame ran %d callbacks, want 0", ran)
	}
	if bFired != 0 {
		t.Fatalf("B must never fire, got %d", bFired)
	}
}

func TestFrameQueueSharedTimestamp(t *testing.T) {
	start := time.Unix(2000, 0).UTC()
	clk := NewFakeClock(start)
	l := New(1, clk)

	var times []time.Time
	l.RequestAnimationFrame(func(ts time.Time) {
		times = append(times, ts)
		// Even if clock advances mid-frame, sibling callbacks in the same frame
		// must receive the same frame timestamp.
		clk.Advance(5 * time.Millisecond)
	})
	l.RequestAnimationFrame(func(ts time.Time) {
		times = append(times, ts)
	})

	clk.Advance(16 * time.Millisecond)
	if ran := l.RunFrame(); ran != 2 {
		t.Fatalf("RunFrame ran %d, want 2", ran)
	}
	if len(times) != 2 || !times[0].Equal(times[1]) {
		t.Fatalf("callbacks in same frame received different timestamps: %v", times)
	}
	if got := l.Elapsed(times[0]); got != 16*time.Millisecond {
		t.Fatalf("frame timestamp elapsed = %v, want 16ms", got)
	}
}

func TestTimerDeadlinePreemption(t *testing.T) {
	// P05.19: schedule 500ms timer then insert 10ms timer -> NextDeadline moves to 10ms.
	start := time.Unix(3000, 0).UTC()
	clk := NewFakeClock(start)
	l := New(1, clk)

	if _, ok := l.NextDeadline(); ok {
		t.Fatal("expected no deadline on empty loop")
	}

	var order []string
	l.SetTimeout(500*time.Millisecond, func() { order = append(order, "500ms") })
	d1, ok := l.NextDeadline()
	if !ok || !d1.Equal(start.Add(500*time.Millisecond)) {
		t.Fatalf("after 500ms timer: NextDeadline = (%v, %v), want (%v, true)", d1, ok, start.Add(500*time.Millisecond))
	}

	l.SetTimeout(10*time.Millisecond, func() { order = append(order, "10ms") })
	d2, ok := l.NextDeadline()
	if !ok || !d2.Equal(start.Add(10*time.Millisecond)) {
		t.Fatalf("after 10ms timer: NextDeadline = (%v, %v), want (%v, true)", d2, ok, start.Add(10*time.Millisecond))
	}

	clk.Advance(10 * time.Millisecond)
	if ran := l.RunDue(); ran != 1 {
		t.Fatalf("at 10ms: RunDue ran %d, want 1", ran)
	}
	if !slices.Equal(order, []string{"10ms"}) {
		t.Fatalf("at 10ms: order = %v, want [10ms]", order)
	}

	d3, ok := l.NextDeadline()
	if !ok || !d3.Equal(start.Add(500*time.Millisecond)) {
		t.Fatalf("after 10ms fired: NextDeadline = (%v, %v), want (%v, true)", d3, ok, start.Add(500*time.Millisecond))
	}
}

func TestTimerZeroDelayAndInterval(t *testing.T) {
	// P05.10 & P05.11: zero-delay runs after current task + microtasks,
	// cancelled timers never fire, interval cancels itself inside callback,
	// bounded catch-up after long pause, and Dispose stops active interval.
	start := time.Unix(4000, 0).UTC()
	clk := NewFakeClock(start)
	l := New(1, clk)

	var trace []string
	var cancelledFired bool
	l.RunTask(func() {
		trace = append(trace, "task")
		l.SetTimeout(0, func() {
			trace = append(trace, "zero-timer")
		})
		cancelID := l.SetTimeout(0, func() {
			cancelledFired = true
		})
		l.ClearTimeout(cancelID)
		l.QueueMicrotask(func() {
			trace = append(trace, "microtask-1")
			l.QueueMicrotask(func() {
				trace = append(trace, "microtask-2")
			})
		})
		trace = append(trace, "task-end")
	})

	// Immediately after RunTask, microtasks have drained, but zero-delay timer has not run yet.
	if !slices.Equal(trace, []string{"task", "task-end", "microtask-1", "microtask-2"}) {
		t.Fatalf("after RunTask: trace = %v", trace)
	}
	if ran := l.RunDue(); ran != 1 {
		t.Fatalf("RunDue ran %d, want 1", ran)
	}
	if cancelledFired {
		t.Fatal("cancelled timeout fired")
	}
	if !slices.Equal(trace, []string{"task", "task-end", "microtask-1", "microtask-2", "zero-timer"}) {
		t.Fatalf("after RunDue: trace = %v", trace)
	}

	// Self-cancelling interval.
	var selfCount int
	var selfID TimerID
	selfID = l.SetInterval(20*time.Millisecond, func() {
		selfCount++
		if selfCount == 3 {
			l.ClearInterval(selfID)
		}
	})
	for range 5 {
		clk.Advance(20 * time.Millisecond)
		l.RunDue()
	}
	if selfCount != 3 {
		t.Fatalf("self-cancelling interval ran %d times, want 3", selfCount)
	}

	// Bounded catch-up after a long pause (10x interval -> fires once per RunDue).
	var pauseCount int
	pauseID := l.SetInterval(50*time.Millisecond, func() {
		pauseCount++
	})
	clk.Advance(500 * time.Millisecond)
	if ran := l.RunDue(); ran != 1 {
		t.Fatalf("after 500ms pause: RunDue ran %d, want 1 (bounded catch-up)", ran)
	}
	if pauseCount != 1 {
		t.Fatalf("pauseCount = %d, want 1", pauseCount)
	}
	next, ok := l.NextDeadline()
	wantNext := clk.Now().Add(50 * time.Millisecond)
	if !ok || !next.Equal(wantNext) {
		t.Fatalf("next interval deadline = (%v, %v), want (%v, true)", next, ok, wantNext)
	}

	// Disposing stops the active interval immediately.
	l.Dispose()
	if _, ok := l.NextDeadline(); ok {
		t.Fatal("expected no deadlines after Dispose")
	}
	clk.Advance(100 * time.Millisecond)
	if ran := l.RunDue(); ran != 0 {
		t.Fatalf("after Dispose: RunDue ran %d, want 0", ran)
	}
	if pauseCount != 1 {
		t.Fatalf("disposed interval fired: pauseCount = %d, want 1", pauseCount)
	}
	// ClearInterval after Dispose is a safe no-op.
	l.ClearInterval(pauseID)
}

func TestD2CallbackOrder(t *testing.T) {
	// P05.09, P05.10: Fixture D2 click -> promise -> microtask -> timer.
	start := time.Unix(5000, 0).UTC()
	clk := NewFakeClock(start)
	l := New(1, clk)
	reg := NewListenerRegistry()

	const (
		docNode NodeID = 1
		btnNode NodeID = 2
	)
	var (
		n     int
		count string
		log   []string
	)
	reg.AddEventListener(btnNode, "click", 1, func(ev *Event) error {
		n++
		count = fmt.Sprintf("%d", n)
		log = append(log, fmt.Sprintf("click %d", n))
		// Promise.resolve().then(...)
		l.QueueMicrotask(func() {
			log = append(log, "promise")
		})
		// queueMicrotask(...)
		l.QueueMicrotask(func() {
			log = append(log, "microtask")
		})
		// setTimeout(..., 0)
		l.SetTimeout(0, func() {
			log = append(log, "timer")
		})
		return nil
	}, ListenerOptions{})

	ev := &Event{Type: "click", Bubbles: true, Cancelable: true}
	l.DispatchEvent(reg, []NodeID{docNode, btnNode}, ev)

	// After dispatch, promise and microtask have drained, timer is pending.
	if count != "1" {
		t.Fatalf("count = %q, want 1", count)
	}
	if !slices.Equal(log, []string{"click 1", "promise", "microtask"}) {
		t.Fatalf("before timer turn: log = %v", log)
	}

	// Next turn executes the 0ms timer.
	if ran := l.RunDue(); ran != 1 {
		t.Fatalf("RunDue ran %d, want 1", ran)
	}
	want := []string{"click 1", "promise", "microtask", "timer"}
	if !slices.Equal(log, want) {
		t.Fatalf("D2 log = %v, want %v", log, want)
	}
}

func TestWorkerWakeupAndStaleGeneration(t *testing.T) {
	// P05.08, P05.14: worker calls Post concurrently -> Wake fires;
	// stale generation after Reset is ignored.
	clk := NewFakeClock(time.Unix(6000, 0).UTC())
	l := New(1, clk)

	var executed atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		if !l.Post(1, func() { executed.Add(1) }) {
			t.Errorf("Post(gen=1) returned false, want true")
		}
	}()

	select {
	case <-l.Wake():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Wake() signal from worker Post")
	}
	<-done

	if ran := l.DrainPosted(); ran != 1 || executed.Load() != 1 {
		t.Fatalf("DrainPosted = %d, executed = %d, want 1/1", ran, executed.Load())
	}

	// Queue a task for gen=1, then Reset to gen=2 before draining.
	var staleRan atomic.Bool
	if !l.Post(1, func() { staleRan.Store(true) }) {
		t.Fatal("Post(gen=1) before Reset should succeed")
	}
	l.Reset(2)

	// Posting with old generation 1 must be rejected.
	if l.Post(1, func() { staleRan.Store(true) }) {
		t.Fatal("Post(gen=1) after Reset(2) should return false")
	}
	if ran := l.DrainPosted(); ran != 0 {
		t.Fatalf("DrainPosted after Reset(2) ran %d, want 0", ran)
	}
	if staleRan.Load() {
		t.Fatal("stale generation callback executed")
	}

	// Concurrent race check: multiple workers posting across generations while
	// the owning loop resets and drains.
	var wg sync.WaitGroup
	var gen2Ran atomic.Int32
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for range 50 {
				l.Post(1, func() { staleRan.Store(true) })
				l.Post(2, func() { gen2Ran.Add(1) })
				_ = l.Generation()
				_ = l.Disposed()
			}
		}(i)
	}
	for range 20 {
		l.DrainPosted()
	}
	wg.Wait()
	l.DrainPosted()

	if staleRan.Load() {
		t.Fatal("stale gen=1 callback ran during concurrent stress")
	}
	if gen2Ran.Load() != 8*50 {
		t.Fatalf("gen2Ran = %d, want %d", gen2Ran.Load(), 8*50)
	}
}

func TestActivationDedup(t *testing.T) {
	// P05.18: same physical activation ID only activates once.
	clk := NewFakeClock(time.Unix(7000, 0).UTC())
	l := New(1, clk)

	const physicalClickID uint64 = 42
	activations := 0

	// Simulate pointer-up trying to activate, followed by default button activation
	// with the same physical activation ID.
	if l.RecordActivation(physicalClickID) {
		activations++
	}
	if l.RecordActivation(physicalClickID) {
		activations++
	}
	if activations != 1 {
		t.Fatalf("activations = %d, want 1", activations)
	}

	// Zero ID is rejected.
	if l.RecordActivation(0) {
		t.Fatal("RecordActivation(0) returned true, want false")
	}

	// New physical activation ID succeeds.
	if !l.RecordActivation(43) {
		t.Fatal("RecordActivation(43) returned false, want true")
	}

	// Reset clears activation history for the new document.
	l.Reset(2)
	if !l.RecordActivation(physicalClickID) {
		t.Fatal("after Reset, RecordActivation(42) should succeed again")
	}
}

func TestMicrotaskSafetyCap(t *testing.T) {
	clk := NewFakeClock(time.Unix(8000, 0).UTC())
	l := New(1, clk)
	l.MaxMicrotasks = 10

	var reported error
	l.OnError = func(err error) { reported = err }

	var spin func()
	spin = func() {
		l.QueueMicrotask(spin)
	}
	l.QueueMicrotask(spin)

	ran := l.DrainMicrotasks()
	if ran != 10 {
		t.Fatalf("ran = %d, want 10", ran)
	}
	if !errors.Is(reported, ErrMicrotaskLimit) {
		t.Fatalf("reported error = %v, want ErrMicrotaskLimit", reported)
	}
}

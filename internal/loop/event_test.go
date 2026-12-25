package loop

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestEventCaptureTargetBubble(t *testing.T) {
	// P05.02, P05.03, P05.04, P05.05
	const (
		doc   NodeID = 1
		outer NodeID = 2
		inc   NodeID = 3
	)
	path := []NodeID{doc, outer, inc}

	t.Run("capture target bubble and target/currentTarget", func(t *testing.T) {
		reg := NewListenerRegistry()
		var trace []string

		record := func(label string) func(*Event) error {
			return func(ev *Event) error {
				trace = append(trace, fmt.Sprintf("%s:%s:t=%d:ct=%d", label, ev.Phase, ev.Target, ev.CurrentTarget))
				return nil
			}
		}

		reg.AddEventListener(outer, "click", 1, record("outer-cap"), ListenerOptions{Capture: true})
		// Duplicate registration (same node, type, id, capture) must be ignored.
		reg.AddEventListener(outer, "click", 1, record("outer-cap-dup"), ListenerOptions{Capture: true})
		// Same listenerID with different capture flag is distinct.
		reg.AddEventListener(outer, "click", 1, record("outer-bub"), ListenerOptions{Capture: false})

		// At target, listeners fire in registration order regardless of capture flag.
		reg.AddEventListener(inc, "click", 2, record("inc-1"), ListenerOptions{Capture: false})
		reg.AddEventListener(inc, "click", 3, record("inc-2"), ListenerOptions{Capture: true})

		ev := &Event{Type: "click", Bubbles: true, Cancelable: true}
		if notPrevented := reg.Dispatch(path, ev, nil); !notPrevented {
			t.Fatal("Dispatch returned false, want true")
		}

		want := []string{
			"outer-cap:capturing:t=3:ct=2",
			"inc-1:at-target:t=3:ct=3",
			"inc-2:at-target:t=3:ct=3",
			"outer-bub:bubbling:t=3:ct=2",
		}
		if !slices.Equal(trace, want) {
			t.Fatalf("trace = %v\nwant  = %v", trace, want)
		}
		if ev.Phase != PhaseNone || ev.CurrentTarget != 0 {
			t.Fatalf("post-dispatch state: phase=%v currentTarget=%d, want none/0", ev.Phase, ev.CurrentTarget)
		}

		// Non-bubbling event skips bubble phase.
		trace = nil
		nonBubble := &Event{Type: "click", Bubbles: false}
		reg.Dispatch(path, nonBubble, nil)
		wantNoBubble := []string{
			"outer-cap:capturing:t=3:ct=2",
			"inc-1:at-target:t=3:ct=3",
			"inc-2:at-target:t=3:ct=3",
		}
		if !slices.Equal(trace, wantNoBubble) {
			t.Fatalf("non-bubbling trace = %v, want %v", trace, wantNoBubble)
		}
	})

	t.Run("once and self-removal do not skip siblings", func(t *testing.T) {
		reg := NewListenerRegistry()
		var trace []string

		reg.AddEventListener(inc, "click", 1, func(ev *Event) error {
			trace = append(trace, "once-1")
			return nil
		}, ListenerOptions{Once: true})

		reg.AddEventListener(inc, "click", 2, func(ev *Event) error {
			trace = append(trace, "self-remove-2")
			reg.RemoveEventListener(inc, "click", 2, false)
			// Also remove sibling 3 before it runs.
			reg.RemoveEventListener(inc, "click", 3, false)
			return nil
		}, ListenerOptions{})

		reg.AddEventListener(inc, "click", 3, func(ev *Event) error {
			trace = append(trace, "removed-sibling-3")
			return nil
		}, ListenerOptions{})

		reg.AddEventListener(inc, "click", 4, func(ev *Event) error {
			trace = append(trace, "sibling-4")
			return nil
		}, ListenerOptions{})

		reg.Dispatch(path, &Event{Type: "click", Bubbles: true}, nil)
		wantFirst := []string{"once-1", "self-remove-2", "sibling-4"}
		if !slices.Equal(trace, wantFirst) {
			t.Fatalf("first dispatch = %v, want %v", trace, wantFirst)
		}

		// Second dispatch: once-1, self-remove-2, and removed-sibling-3 are gone; only sibling-4 runs.
		trace = nil
		reg.Dispatch(path, &Event{Type: "click", Bubbles: true}, nil)
		if !slices.Equal(trace, []string{"sibling-4"}) {
			t.Fatalf("second dispatch = %v, want [sibling-4]", trace)
		}
	})

	t.Run("stopPropagation and stopImmediatePropagation", func(t *testing.T) {
		reg := NewListenerRegistry()
		var trace []string

		reg.AddEventListener(inc, "click", 1, func(ev *Event) error {
			trace = append(trace, "target-1")
			ev.StopPropagation()
			return nil
		}, ListenerOptions{})
		reg.AddEventListener(inc, "click", 2, func(ev *Event) error {
			trace = append(trace, "target-2")
			return nil
		}, ListenerOptions{})
		reg.AddEventListener(outer, "click", 3, func(ev *Event) error {
			trace = append(trace, "outer-bubble")
			return nil
		}, ListenerOptions{})

		reg.Dispatch(path, &Event{Type: "click", Bubbles: true}, nil)
		if !slices.Equal(trace, []string{"target-1", "target-2"}) {
			t.Fatalf("stopPropagation trace = %v, want [target-1 target-2]", trace)
		}

		// Now test StopImmediatePropagation.
		reg2 := NewListenerRegistry()
		trace = nil
		reg2.AddEventListener(inc, "click", 1, func(ev *Event) error {
			trace = append(trace, "target-1")
			ev.StopImmediatePropagation()
			return nil
		}, ListenerOptions{})
		reg2.AddEventListener(inc, "click", 2, func(ev *Event) error {
			trace = append(trace, "target-2")
			return nil
		}, ListenerOptions{})
		reg2.AddEventListener(outer, "click", 3, func(ev *Event) error {
			trace = append(trace, "outer-bubble")
			return nil
		}, ListenerOptions{})

		reg2.Dispatch(path, &Event{Type: "click", Bubbles: true}, nil)
		if !slices.Equal(trace, []string{"target-1"}) {
			t.Fatalf("stopImmediatePropagation trace = %v, want [target-1]", trace)
		}
	})

	t.Run("preventDefault respects Cancelable", func(t *testing.T) {
		reg := NewListenerRegistry()
		reg.AddEventListener(inc, "click", 1, func(ev *Event) error {
			ev.PreventDefault()
			return nil
		}, ListenerOptions{})

		cancelable := &Event{Type: "click", Bubbles: true, Cancelable: true}
		if reg.Dispatch(path, cancelable, nil) {
			t.Fatal("cancelable prevented event returned true, want false")
		}
		if !cancelable.DefaultPrevented() {
			t.Fatal("expected DefaultPrevented() == true")
		}

		nonCancelable := &Event{Type: "click", Bubbles: true, Cancelable: false}
		if !reg.Dispatch(path, nonCancelable, nil) {
			t.Fatal("non-cancelable event returned false, want true")
		}
		if nonCancelable.DefaultPrevented() {
			t.Fatal("expected DefaultPrevented() == false for non-cancelable event")
		}
	})
}

func TestNavigateDuringCaptureAndListenerError(t *testing.T) {
	// P05.20 & P05.21
	const (
		doc   NodeID = 1
		outer NodeID = 2
		inc   NodeID = 3
	)
	path := []NodeID{doc, outer, inc}

	t.Run("navigate during capture halts target and bubble", func(t *testing.T) {
		clk := NewFakeClock(time.Unix(9000, 0).UTC())
		l := New(1, clk)
		reg := NewListenerRegistry()

		var trace []string
		// Schedule a timer and microtask on gen=1 that must also be cancelled on navigation.
		l.SetTimeout(10*time.Millisecond, func() { trace = append(trace, "old-timer") })

		reg.AddEventListener(outer, "click", 1, func(ev *Event) error {
			trace = append(trace, "capture-nav")
			// Simulate navigation to generation 2.
			l.Reset(2)
			return nil
		}, ListenerOptions{Capture: true})
		reg.AddEventListener(outer, "click", 2, func(ev *Event) error {
			trace = append(trace, "capture-sibling")
			return nil
		}, ListenerOptions{Capture: true})
		reg.AddEventListener(inc, "click", 3, func(ev *Event) error {
			trace = append(trace, "target")
			return nil
		}, ListenerOptions{})
		reg.AddEventListener(outer, "click", 4, func(ev *Event) error {
			trace = append(trace, "bubble")
			return nil
		}, ListenerOptions{})

		l.DispatchEvent(reg, path, &Event{Type: "click", Bubbles: true, Cancelable: true})
		clk.Advance(50 * time.Millisecond)
		l.RunDue()

		if !slices.Equal(trace, []string{"capture-nav"}) {
			t.Fatalf("trace after navigation during capture = %v, want [capture-nav]", trace)
		}
		if l.Generation() != 2 {
			t.Fatalf("Generation = %d, want 2", l.Generation())
		}
	})

	t.Run("listener error does not block sibling or future input", func(t *testing.T) {
		clk := NewFakeClock(time.Unix(9100, 0).UTC())
		l := New(1, clk)
		reg := NewListenerRegistry()

		boom := errors.New("listener exploded")
		var (
			reported []error
			trace    []string
		)
		l.OnError = func(err error) {
			reported = append(reported, err)
		}

		reg.AddEventListener(inc, "click", 1, func(ev *Event) error {
			trace = append(trace, "listener-1")
			return boom
		}, ListenerOptions{})
		reg.AddEventListener(inc, "click", 2, func(ev *Event) error {
			trace = append(trace, "listener-2")
			return nil
		}, ListenerOptions{})

		// First click: listener 1 errors, listener 2 still runs.
		l.DispatchEvent(reg, path, &Event{Type: "click", Bubbles: true, Cancelable: true})
		if !slices.Equal(trace, []string{"listener-1", "listener-2"}) {
			t.Fatalf("first click trace = %v, want [listener-1 listener-2]", trace)
		}
		if len(reported) != 1 || !errors.Is(reported[0], boom) {
			t.Fatalf("reported errors = %v, want [%v]", reported, boom)
		}

		// Subsequent input still works.
		trace = nil
		l.DispatchEvent(reg, path, &Event{Type: "click", Bubbles: true, Cancelable: true})
		if !slices.Equal(trace, []string{"listener-1", "listener-2"}) {
			t.Fatalf("second click trace = %v, want [listener-1 listener-2]", trace)
		}
		if len(reported) != 2 {
			t.Fatalf("reported errors count = %d, want 2", len(reported))
		}
	})
}

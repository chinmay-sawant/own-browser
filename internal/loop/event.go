package loop

// NodeID identifies a DOM node in an event dispatch path.
type NodeID uint64

// Phase identifies the current DOM event propagation phase.
type Phase uint8

const (
	// PhaseNone indicates the event is not currently being dispatched.
	PhaseNone Phase = iota
	// PhaseCapturing indicates the event is traversing root toward target.
	PhaseCapturing
	// PhaseAtTarget indicates the event is at its target node.
	PhaseAtTarget
	// PhaseBubbling indicates the event is traversing target's parent toward root.
	PhaseBubbling
)

// String returns a human-readable phase name.
func (p Phase) String() string {
	switch p {
	case PhaseNone:
		return "none"
	case PhaseCapturing:
		return "capturing"
	case PhaseAtTarget:
		return "at-target"
	case PhaseBubbling:
		return "bubbling"
	default:
		return "unknown"
	}
}

// Event represents a DOM event dispatched along a node path.
type Event struct {
	Type          string
	Key           string // KeyboardEvent.key, empty for non-keyboard events
	Bubbles       bool
	Cancelable    bool
	Submitter     NodeID
	Target        NodeID
	CurrentTarget NodeID
	Phase         Phase

	defaultPrevented            bool
	propagationStopped          bool
	immediatePropagationStopped bool
}

// DefaultPrevented reports whether PreventDefault was called on a cancelable event.
func (e *Event) DefaultPrevented() bool {
	return e.defaultPrevented
}

// PreventDefault marks the event's default action as prevented if Cancelable is true.
func (e *Event) PreventDefault() {
	if e.Cancelable {
		e.defaultPrevented = true
	}
}

// StopPropagation prevents further propagation through subsequent nodes in the path.
func (e *Event) StopPropagation() {
	e.propagationStopped = true
}

// StopImmediatePropagation prevents any remaining listeners (including those on
// the current node) from being invoked.
func (e *Event) StopImmediatePropagation() {
	e.propagationStopped = true
	e.immediatePropagationStopped = true
}

// ListenerOptions configures event listener registration.
type ListenerOptions struct {
	Capture bool
	Once    bool
}

type listenerKey struct {
	node      NodeID
	eventType string
}

type listenerEntry struct {
	id      uint64
	capture bool
	once    bool
	fn      func(*Event) error
	removed bool
}

// ListenerRegistry stores DOM event listeners keyed by (NodeID, eventType) and
// dispatches events across capture, target, and bubble phases.
type ListenerRegistry struct {
	listeners map[listenerKey][]*listenerEntry
}

// NewListenerRegistry constructs an empty ListenerRegistry.
func NewListenerRegistry() *ListenerRegistry {
	return &ListenerRegistry{
		listeners: make(map[listenerKey][]*listenerEntry),
	}
}

// Listens reports whether any registered target needs one of the named events.
func (r *ListenerRegistry) Listens(types ...string) bool {
	for k := range r.listeners {
		for _, name := range types {
			if k.eventType == name {
				return true
			}
		}
	}
	return false
}

// AddEventListener registers fn for (node, eventType). Duplicate registrations
// with the same (node, eventType, listenerID, opts.Capture) are ignored.
func (r *ListenerRegistry) AddEventListener(
	node NodeID,
	eventType string,
	listenerID uint64,
	fn func(*Event) error,
	opts ListenerOptions,
) {
	if fn == nil {
		return
	}
	if r.listeners == nil {
		r.listeners = make(map[listenerKey][]*listenerEntry)
	}
	key := listenerKey{node: node, eventType: eventType}
	list := r.listeners[key]
	for _, existing := range list {
		if existing.id == listenerID && existing.capture == opts.Capture {
			return
		}
	}
	r.listeners[key] = append(list, &listenerEntry{
		id:      listenerID,
		capture: opts.Capture,
		once:    opts.Once,
		fn:      fn,
	})
}

// RemoveEventListener removes the listener matching (node, eventType,
// listenerID, capture). Safe to call during dispatch without skipping
// unrelated listeners.
func (r *ListenerRegistry) RemoveEventListener(
	node NodeID,
	eventType string,
	listenerID uint64,
	capture bool,
) {
	if r.listeners == nil {
		return
	}
	key := listenerKey{node: node, eventType: eventType}
	list := r.listeners[key]
	for i, entry := range list {
		if entry.id == listenerID && entry.capture == capture {
			entry.removed = true
			copy(list[i:], list[i+1:])
			list[len(list)-1] = nil
			list = list[:len(list)-1]
			if len(list) == 0 {
				delete(r.listeners, key)
			} else {
				r.listeners[key] = list
			}
			return
		}
	}
}

// PruneTargets drops registrations for garbage-collected targets and returns
// the number of remaining node/type pairs.
func (r *ListenerRegistry) PruneTargets(alive func(NodeID) bool) int {
	for key, entries := range r.listeners {
		if !alive(key.node) {
			for _, entry := range entries {
				entry.removed = true
			}
			delete(r.listeners, key)
		}
	}
	return len(r.listeners)
}

// Clear removes all registered listeners, marking them removed so any in-flight
// dispatch skips them.
func (r *ListenerRegistry) Clear() {
	for _, list := range r.listeners {
		for _, entry := range list {
			entry.removed = true
		}
	}
	clear(r.listeners)
}

// Dispatch dispatches ev along path (root-to-target, where path[len(path)-1]
// is the target node). Errors returned by listeners are passed to onError
// without aborting remaining listeners. Returns !ev.DefaultPrevented().
func (r *ListenerRegistry) Dispatch(path []NodeID, ev *Event, onError func(error)) bool {
	return r.DispatchUntil(path, ev, onError, nil)
}

// DispatchUntil behaves like Dispatch, but checks shouldStop before each phase
// and listener invocation; if shouldStop returns true (for example, because a
// listener triggered navigation or document disposal), dispatch halts
// immediately.
func (r *ListenerRegistry) DispatchUntil(
	path []NodeID,
	ev *Event,
	onError func(error),
	shouldStop func() bool,
) bool {
	if ev == nil {
		return true
	}
	if len(path) == 0 {
		return !ev.DefaultPrevented()
	}

	target := path[len(path)-1]
	ev.Target = target
	defer func() {
		ev.Phase = PhaseNone
		ev.CurrentTarget = 0
	}()

	stopped := func() bool {
		return ev.propagationStopped || (shouldStop != nil && shouldStop())
	}

	// 1. Capture phase: root -> parent of target.
	for i := 0; i < len(path)-1; i++ {
		if stopped() {
			return !ev.DefaultPrevented()
		}
		ev.Phase = PhaseCapturing
		ev.CurrentTarget = path[i]
		r.invokeNode(path[i], ev, onError, shouldStop)
	}

	// 2. Target phase: all listeners on target in registration order.
	if !stopped() {
		ev.Phase = PhaseAtTarget
		ev.CurrentTarget = target
		r.invokeNode(target, ev, onError, shouldStop)
	}

	// 3. Bubble phase: parent of target -> root (only if ev.Bubbles).
	if ev.Bubbles {
		for i := len(path) - 2; i >= 0; i-- {
			if stopped() {
				return !ev.DefaultPrevented()
			}
			ev.Phase = PhaseBubbling
			ev.CurrentTarget = path[i]
			r.invokeNode(path[i], ev, onError, shouldStop)
		}
	}

	return !ev.DefaultPrevented()
}

func (r *ListenerRegistry) invokeNode(
	node NodeID,
	ev *Event,
	onError func(error),
	shouldStop func() bool,
) {
	if r.listeners == nil {
		return
	}
	key := listenerKey{node: node, eventType: ev.Type}
	live := r.listeners[key]
	if len(live) == 0 {
		return
	}
	// Snapshot pointers before invoking so self-removal or newly added
	// listeners do not corrupt iteration or skip siblings.
	snapshot := make([]*listenerEntry, len(live))
	copy(snapshot, live)

	for _, entry := range snapshot {
		if ev.immediatePropagationStopped || (shouldStop != nil && shouldStop()) {
			return
		}
		if entry.removed {
			continue
		}
		switch ev.Phase {
		case PhaseCapturing:
			if !entry.capture {
				continue
			}
		case PhaseBubbling:
			if entry.capture {
				continue
			}
		case PhaseAtTarget:
			// Both capture and bubble listeners fire at target in registration order.
		}

		if entry.once {
			r.RemoveEventListener(node, ev.Type, entry.id, entry.capture)
		}
		if err := entry.fn(ev); err != nil && onError != nil {
			onError(err)
		}
	}
}

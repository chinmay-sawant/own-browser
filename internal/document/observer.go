package document

import "sync"

// MutationOptions configures which mutations a MutationObserver receives for a target.
type MutationOptions struct {
	ChildList             bool
	Attributes            bool
	CharacterData         bool
	Subtree               bool
	AttributeOldValue     bool
	CharacterDataOldValue bool
}

// MutationRecord describes a single observed DOM mutation.
type MutationRecord struct {
	Type          string // "childList", "attributes", or "characterData"
	Target        *Node
	AddedNodes    []*Node
	RemovedNodes  []*Node
	AttributeName string
	OldValue      string
	HasOldValue   bool // distinguishes a previous empty string from null
}

// MutationObserver batches DOM mutation records and delivers them when
// Document.FlushObservers is called.
type MutationObserver struct {
	callback func(records []MutationRecord, observer *MutationObserver)

	mu      sync.Mutex
	targets map[*Node]MutationOptions
	docs    map[*Document]struct{}
	records []MutationRecord
}

// NewMutationObserver creates a new MutationObserver with the given delivery callback.
func NewMutationObserver(callback func(records []MutationRecord, observer *MutationObserver)) *MutationObserver {
	return &MutationObserver{
		callback: callback,
		targets:  make(map[*Node]MutationOptions),
		docs:     make(map[*Document]struct{}),
	}
}

// Observe starts (or updates) observing target with opts.
func (o *MutationObserver) Observe(target *Node, opts MutationOptions) {
	if target == nil || target.owner == nil {
		return
	}
	d := target.owner
	// Lock order: d.mu -> o.mu.
	d.mu.Lock()
	o.mu.Lock()
	o.targets[target] = opts
	o.docs[d] = struct{}{}
	d.observers[o] = struct{}{}
	o.mu.Unlock()
	d.mu.Unlock()
}

// Disconnect stops observing all targets and clears any pending queued records.
func (o *MutationObserver) Disconnect() {
	o.mu.Lock()
	docs := make([]*Document, 0, len(o.docs))
	for d := range o.docs {
		docs = append(docs, d)
	}
	o.targets = make(map[*Node]MutationOptions)
	o.docs = make(map[*Document]struct{})
	o.records = nil
	o.mu.Unlock()

	for _, d := range docs {
		d.mu.Lock()
		o.mu.Lock()
		if _, stillObserved := o.docs[d]; !stillObserved {
			delete(d.observers, o)
		}
		o.mu.Unlock()
		d.mu.Unlock()
	}
}

// TakeRecords drains and returns all pending MutationRecords for this observer
// without invoking the callback.
func (o *MutationObserver) TakeRecords() []MutationRecord {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.records) == 0 {
		return nil
	}
	out := o.records
	o.records = nil
	return out
}

// FlushObservers delivers all queued MutationRecords to registered observers
// on this document. Callbacks run outside all document locks so re-entrant
// DOM edits, Observe, Disconnect, or TakeRecords calls are safe.
func (d *Document) FlushObservers() {
	d.mu.RLock()
	observers := make([]*MutationObserver, 0, len(d.observers))
	for obs := range d.observers {
		observers = append(observers, obs)
	}
	d.mu.RUnlock()

	for _, obs := range observers {
		records := obs.TakeRecords()
		if len(records) > 0 && obs.callback != nil {
			obs.callback(records, obs)
		}
	}
}

func (d *Document) notifyChildListLocked(target *Node, added, removed []*Node) {
	if len(d.observers) == 0 {
		return
	}
	for obs := range d.observers {
		obs.mu.Lock()
		if obs.matchesLocked(target, "childList") {
			rec := MutationRecord{
				Type:   "childList",
				Target: target,
			}
			if len(added) > 0 {
				rec.AddedNodes = append([]*Node(nil), added...)
			}
			if len(removed) > 0 {
				rec.RemovedNodes = append([]*Node(nil), removed...)
			}
			obs.records = append(obs.records, rec)
		}
		obs.mu.Unlock()
	}
}

func (d *Document) notifyAttributeLocked(target *Node, attrName, oldVal string, existed bool) {
	if len(d.observers) == 0 {
		return
	}
	for obs := range d.observers {
		obs.mu.Lock()
		matched, wantOld := obs.matchesAttrLocked(target)
		if matched {
			rec := MutationRecord{
				Type:          "attributes",
				Target:        target,
				AttributeName: attrName,
			}
			if wantOld && existed {
				rec.HasOldValue = true
				rec.OldValue = oldVal
			}
			obs.records = append(obs.records, rec)
		}
		obs.mu.Unlock()
	}
}

func (d *Document) notifyCharacterDataLocked(target *Node, oldVal string) {
	if len(d.observers) == 0 {
		return
	}
	for obs := range d.observers {
		obs.mu.Lock()
		matched, wantOld := obs.matchesCharDataLocked(target)
		if matched {
			rec := MutationRecord{
				Type:   "characterData",
				Target: target,
			}
			if wantOld {
				rec.HasOldValue = true
				rec.OldValue = oldVal
			}
			obs.records = append(obs.records, rec)
		}
		obs.mu.Unlock()
	}
}

func (o *MutationObserver) matchesLocked(target *Node, kind string) bool {
	for cur := target; cur != nil; cur = cur.parent {
		opts, ok := o.targets[cur]
		if !ok {
			continue
		}
		if cur != target && !opts.Subtree {
			continue
		}
		if kind == "childList" && opts.ChildList {
			return true
		}
	}
	return false
}

func (o *MutationObserver) matchesAttrLocked(target *Node) (matched bool, wantOld bool) {
	for cur := target; cur != nil; cur = cur.parent {
		opts, ok := o.targets[cur]
		if !ok {
			continue
		}
		if cur != target && !opts.Subtree {
			continue
		}
		if opts.Attributes || opts.AttributeOldValue {
			matched = true
			if opts.AttributeOldValue {
				wantOld = true
			}
		}
	}
	return matched, wantOld
}

func (o *MutationObserver) matchesCharDataLocked(target *Node) (matched bool, wantOld bool) {
	for cur := target; cur != nil; cur = cur.parent {
		opts, ok := o.targets[cur]
		if !ok {
			continue
		}
		if cur != target && !opts.Subtree {
			continue
		}
		if opts.CharacterData || opts.CharacterDataOldValue {
			matched = true
			if opts.CharacterDataOldValue {
				wantOld = true
			}
		}
	}
	return matched, wantOld
}

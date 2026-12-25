package script

import (
	"context"
	"errors"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/hajimehoshi/ekuma"
)

// The first mutation schedules delivery in the same queue as Promise.then.
// Further edits before that checkpoint share a batch. An observer that writes
// during delivery queues a fresh job instead of recursively invoking itself.
func (r *Runtime) mutator(fn ekuma.Func) ekuma.Func {
	return func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
		v, err := fn(ctx, this, args)
		if err == nil && len(r.observers) > 0 && !r.observerPending {
			r.observerPending = true
			_, err = r.queueObserverFlush.Invoke(ctx)
		}
		return v, err
	}
}

func (r *Runtime) flushObservers(ctx context.Context, _ ekuma.Value, _ []ekuma.Value) (any, error) {
	r.observerPending = false
	r.doc.FlushObservers()
	return ekuma.Undefined(), nil
}

func (r *Runtime) newObserver(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	cb := args[0]
	obs := document.NewMutationObserver(func(records []document.MutationRecord, _ *document.MutationObserver) {
		if r.Disposed() {
			return
		}
		ctx, cancel := r.callbackContext()
		defer cancel()
		values, err := r.wrapRecords(ctx, records)
		if err != nil {
			r.handleVMError(ctx, err)
			r.evLoop.ReportError(err)
			return
		}
		r.invokeCallback(cb, values)
	})
	return map[string]any{
		"observe": ekuma.Func(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			if len(args) < 2 || args[1].Type() != ekuma.TypeObject {
				return nil, errors.New("observe requires a target and options")
			}
			n, err := requireThisNode(args[0])
			if err != nil {
				return nil, err
			}
			var opts document.MutationOptions
			for name, field := range map[string]*bool{
				"attributes": &opts.Attributes, "attributeOldValue": &opts.AttributeOldValue,
				"childList": &opts.ChildList, "subtree": &opts.Subtree,
				"characterData": &opts.CharacterData, "characterDataOldValue": &opts.CharacterDataOldValue,
			} {
				v, err := args[1].Get(ctx, name)
				if err != nil {
					return nil, err
				}
				*field = v.Truthy()
			}
			if !opts.Attributes && !opts.AttributeOldValue && !opts.ChildList && !opts.CharacterData && !opts.CharacterDataOldValue {
				return nil, errors.New("observe requires a mutation type")
			}
			obs.Observe(n, opts)
			r.observers[obs] = struct{}{}
			return ekuma.Undefined(), nil
		}),
		"disconnect": ekuma.Func(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			obs.Disconnect()
			delete(r.observers, obs)
			return ekuma.Undefined(), nil
		}),
		"takeRecords": ekuma.Func(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			return r.wrapRecords(ctx, obs.TakeRecords())
		}),
	}, nil
}

func (r *Runtime) wrapRecords(ctx context.Context, records []document.MutationRecord) ([]any, error) {
	values := make([]any, len(records))
	for i, record := range records {
		n, err := r.wrapNode(ctx, record.Target)
		if err != nil {
			return nil, err
		}
		added, err := r.wrapNodeSlice(ctx, record.AddedNodes)
		if err != nil {
			return nil, err
		}
		removed, err := r.wrapNodeSlice(ctx, record.RemovedNodes)
		if err != nil {
			return nil, err
		}
		var attr, old any
		if record.AttributeName != "" {
			attr = record.AttributeName
		}
		if record.HasOldValue {
			old = record.OldValue
		}
		values[i] = map[string]any{"type": record.Type, "target": n, "addedNodes": added, "removedNodes": removed, "attributeName": attr, "oldValue": old}
	}
	return values, nil
}

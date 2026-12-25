package script

import (
	"context"
	_ "embed"
	"errors"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/hajimehoshi/ekuma"
)

// Layout is a snapshot taken after flushing any pending document changes.
// X and Y are relative to the viewport. Style uses CSS property names.
type Layout struct {
	X, Y, Width, Height float64
	Style               map[string]string
}

//go:embed browser.js
var browserJS string

func (r *Runtime) installBrowser(ctx context.Context) error {
	s, err := r.vm.ParseScript(ctx, "browser.js", browserJS)
	if err != nil {
		return err
	}
	init, err := s.Evaluate(ctx)
	if err != nil {
		return err
	}
	r.queueObserverFlush, err = init.Invoke(ctx, r.nodeProto, map[string]any{
		"on": r.nodeAddEventListener, "off": r.nodeRemoveEventListener,
		"click": r.nodeClick, "layout": r.layout, "viewport": r.viewport,
		"classList": r.classList, "style": r.style,
		"newObserver": r.newObserver, "flush": r.flushObservers,
		"report": r.reportException,
	})
	return err
}

func (r *Runtime) reportException(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) > 0 {
		err := &ekuma.ScriptError{Value: args[0]}
		if r.opts.OnDiagnostic != nil {
			r.opts.OnDiagnostic(formatDiagnostic(r.sourceURL, err))
		}
		r.evLoop.ReportError(err)
	}
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeClick(ctx context.Context, this ekuma.Value, _ []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if !n.HasAttribute("disabled") {
		_, err = r.DispatchClick(ctx, n)
	}
	return ekuma.Undefined(), err
}

func (r *Runtime) viewport(_ context.Context, _ ekuma.Value, _ []ekuma.Value) (any, error) {
	var width, height, x, y float64
	if r.opts.Viewport != nil {
		width, height, x, y = r.opts.Viewport()
	}
	return map[string]any{"innerWidth": width, "innerHeight": height, "scrollX": x, "scrollY": y}, nil
}

func (r *Runtime) layout(ctx context.Context, this ekuma.Value, _ []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if r.opts.Layout == nil {
		return nil, errors.New("layout unavailable")
	}
	box, err := r.opts.Layout(ctx, n)
	if err != nil {
		return nil, err
	}
	style := make(map[string]any, len(box.Style))
	for k, v := range box.Style {
		style[k] = v
	}
	return map[string]any{
		"style": style,
		"rect": map[string]any{
			"x": box.X, "y": box.Y, "width": box.Width, "height": box.Height,
			"top": box.Y, "left": box.X, "right": box.X + box.Width, "bottom": box.Y + box.Height,
		},
	}, nil
}

func (r *Runtime) classList(ctx context.Context, this ekuma.Value, _ []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	cl := n.ClassList()
	update := func(fn func(...string) error) ekuma.Func {
		return r.mutator(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			tokens := make([]string, len(args))
			for i, v := range args {
				tokens[i] = formatJSValue(v)
			}
			return ekuma.Undefined(), fn(tokens...)
		})
	}
	return map[string]any{
		"add": update(cl.Add), "remove": update(cl.Remove),
		"contains": ekuma.Func(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			return len(args) > 0 && cl.Contains(formatJSValue(args[0])), nil
		}),
		"toggle": r.mutator(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			if len(args) < 1 {
				return nil, document.ErrInvalidToken
			}
			var force []bool
			if len(args) > 1 {
				force = []bool{args[1].Truthy()}
			}
			return cl.Toggle(formatJSValue(args[0]), force...)
		}),
	}, nil
}

func (r *Runtime) style(ctx context.Context, this ekuma.Value, _ []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	style := n.Style()
	return map[string]any{
		"getPropertyValue": ekuma.Func(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			if len(args) < 1 {
				return "", nil
			}
			return style.GetProperty(formatJSValue(args[0])), nil
		}),
		"setProperty": r.mutator(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			if len(args) < 2 {
				return nil, errors.New("setProperty requires name and value")
			}
			style.SetProperty(formatJSValue(args[0]), formatJSValue(args[1]))
			return ekuma.Undefined(), nil
		}),
		"removeProperty": r.mutator(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			if len(args) < 1 {
				return "", nil
			}
			name := formatJSValue(args[0])
			old := style.GetProperty(name)
			style.RemoveProperty(name)
			return old, nil
		}),
	}, nil
}

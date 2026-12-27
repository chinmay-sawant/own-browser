package script

import (
	"context"
	"crypto/rand"
	_ "embed"
	"runtime"

	"errors"
	"fmt"
	"strings"
	"time"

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
		"dispatch": r.nodeDispatchEvent,
		"click":    r.nodeClick, "layout": r.layout, "viewport": r.viewport,
		"classList": r.classList, "style": r.style,
		"runScript": r.runInsertedScript, "onParsed": r.onParsed, "onRendered": r.onRendered, "newObserver": r.newObserver, "flush": r.flushObservers,
		"report":        r.reportException,
		"parseURL":      parseURL,
		"perfNow":       r.perfNow,
		"platform":      navigatorPlatform(runtime.GOOS),
		"timeOrigin":    float64(r.startTime.UnixNano()) / 1e6,
		"randomBytes":   jsRandomBytes,
		"randomUUID":    jsRandomUUID,
		"mseOpen":       r.mseOpen,
		"mseAppend":     r.mseAppend,
		"mseEnd":        r.mseEnd,
		"mediaSetSrc":   r.mediaSetSrc,
		"mediaTime":     r.mediaTime,
		"mediaPlay":     r.mediaPlay,
		"mediaPause":    r.mediaPause,
		"mediaSeek":     r.mediaSeek,
		"mediaSetMuted": r.mediaSetMuted,
		"attachShadow":  r.nodeAttachShadow,
	})
	return err
}

// navigatorPlatform is the navigator.platform string browsers use for goos.
func navigatorPlatform(goos string) string {
	switch goos {
	case "windows":
		return "Win32"
	case "darwin":
		return "MacIntel"
	}
	return "Linux x86_64"
}

func (r *Runtime) mseOpen(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if r.opts.MediaSink == nil || len(args) < 2 {
		return ekuma.Undefined(), nil
	}
	r.opts.MediaSink.OpenMediaSource(args[0].String(), args[1].String())
	return ekuma.Undefined(), nil
}

func (r *Runtime) mseAppend(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if r.opts.MediaSink == nil || len(args) < 2 {
		return ekuma.Undefined(), nil
	}
	mimeType := ""
	if len(args) >= 3 {
		mimeType = args[2].String()
	}
	if len(args) < 4 || args[3].Int() < 0 || args[3].Int() > 64<<20 {
		return nil, errors.New("invalid media buffer length")
	}
	raw := make([]byte, args[3].Int())
	n := ekuma.CopyBytesToGo(raw, args[1])
	return r.opts.MediaSink.AppendMediaBuffer(args[0].String(), mimeType, raw[:n]), nil
}

func (r *Runtime) mseEnd(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if r.opts.MediaSink == nil || len(args) < 1 {
		return ekuma.Undefined(), nil
	}
	r.opts.MediaSink.EndMediaStream(args[0].String())
	return ekuma.Undefined(), nil
}

func (r *Runtime) mediaSetSrc(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if r.opts.MediaSink == nil || len(args) < 2 {
		return ekuma.Undefined(), nil
	}
	r.opts.MediaSink.SetMediaSrc(args[0].String(), args[1].String())
	return ekuma.Undefined(), nil
}

func (r *Runtime) mediaTime(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if r.opts.MediaSink == nil || len(args) == 0 {
		return nil, nil
	}
	return r.opts.MediaSink.MediaTime(args[0].String()), nil
}

func (r *Runtime) mediaPlay(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if r.opts.MediaSink == nil || len(args) < 1 {
		return ekuma.Undefined(), nil
	}
	r.opts.MediaSink.PlayMedia(args[0].String())
	return ekuma.Undefined(), nil
}

func (r *Runtime) mediaPause(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if r.opts.MediaSink == nil || len(args) < 1 {
		return ekuma.Undefined(), nil
	}
	r.opts.MediaSink.PauseMedia(args[0].String())
	return ekuma.Undefined(), nil
}

func (r *Runtime) mediaSeek(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if r.opts.MediaSink == nil || len(args) < 2 {
		return ekuma.Undefined(), nil
	}
	r.opts.MediaSink.SeekMedia(args[0].String(), args[1].Float())
	return ekuma.Undefined(), nil
}

func (r *Runtime) mediaSetMuted(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if r.opts.MediaSink == nil || len(args) < 2 {
		return ekuma.Undefined(), nil
	}
	r.opts.MediaSink.SetMediaMuted(args[0].String(), args[1].Bool())
	return ekuma.Undefined(), nil
}

func (r *Runtime) nodeAttachShadow(ctx context.Context, this ekuma.Value, _ []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	sr, err := n.AttachShadow()
	if err != nil {
		return nil, err
	}
	return r.wrapNode(ctx, sr)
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
		"replace": r.mutator(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			if len(args) < 2 {
				return nil, document.ErrInvalidToken
			}
			oldTok := formatJSValue(args[0])
			newTok := formatJSValue(args[1])
			if !validClassToken(oldTok) || !validClassToken(newTok) {
				return nil, document.ErrInvalidToken
			}
			tokens := classTokens(n)
			idx := -1
			for i, tok := range tokens {
				if tok == oldTok {
					idx = i
					break
				}
			}
			if idx < 0 {
				return false, nil
			}
			out := make([]string, 0, len(tokens))
			seen := make(map[string]struct{}, len(tokens))
			for i, tok := range tokens {
				if i == idx {
					tok = newTok
				}
				if _, dup := seen[tok]; !dup {
					seen[tok] = struct{}{}
					out = append(out, tok)
				}
			}
			n.SetAttribute("class", strings.Join(out, " "))
			return true, nil
		}),
		"item": ekuma.Func(func(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
			if len(args) < 1 {
				return nil, nil
			}
			tokens := classTokens(n)
			idx := int(args[0].Int())
			if idx < 0 || idx >= len(tokens) {
				return nil, nil
			}
			return tokens[idx], nil
		}),
		"_length": ekuma.Func(func(ctx context.Context, _ ekuma.Value, _ []ekuma.Value) (any, error) {
			return len(classTokens(n)), nil
		}),
		"toString": ekuma.Func(func(ctx context.Context, _ ekuma.Value, _ []ekuma.Value) (any, error) {
			raw, _ := n.GetAttribute("class")
			return raw, nil
		}),
	}, nil
}

func validClassToken(tok string) bool {
	if tok == "" {
		return false
	}
	for i := 0; i < len(tok); i++ {
		switch tok[i] {
		case ' ', '\t', '\n', '\f', '\r':
			return false
		}
	}
	return true
}

func classTokens(n *document.Node) []string {
	raw, ok := n.GetAttribute("class")
	if !ok || raw == "" {
		return nil
	}
	var tokens []string
	seen := make(map[string]struct{})
	for _, tok := range strings.Fields(raw) {
		if _, dup := seen[tok]; !dup {
			seen[tok] = struct{}{}
			tokens = append(tokens, tok)
		}
	}
	return tokens
}

func (r *Runtime) perfNow(_ context.Context, _ ekuma.Value, _ []ekuma.Value) (any, error) {
	return float64(time.Since(r.startTime).Nanoseconds()) / 1e6, nil
}

func jsRandomBytes(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) < 1 {
		return nil, errors.New("randomBytes requires a byte length")
	}
	n := int(args[0].Int())
	if n < 0 || n > 65536 {
		return nil, errors.New("QuotaExceededError: requested length exceeds 65536 bytes")
	}
	buf := make([]byte, n)
	if n > 0 {
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
	}
	out := make([]any, n)
	for i, b := range buf {
		out[i] = int(b)
	}
	return out, nil
}

func jsRandomUUID(_ context.Context, _ ekuma.Value, _ []ekuma.Value) (any, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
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

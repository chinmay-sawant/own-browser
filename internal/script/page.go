package script

import (
	"context"
	_ "embed"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/hajimehoshi/ekuma"
)

// StorageBackend backs window.localStorage or window.sessionStorage for one origin.
type StorageBackend interface {
	GetItem(key string) (string, bool)
	SetItem(key, value string) error
	RemoveItem(key string) error
	Clear() error
	Keys() []string
}

// PageOptions is provided only for an embedded browsing context.
type PageOptions struct {
	URL            *url.URL
	State          string
	Transport      http.RoundTripper
	Wake           func()
	ChangeState    func(target *url.URL, state string, replace bool) error
	Traverse       func(delta int)
	LocalStorage   StorageBackend
	SessionStorage StorageBackend
	GetCookie      func() string
	SetCookie      func(string) error
	AllowOrigin    func(*url.URL) bool
}

func (o PageOptions) allowsURL(u *url.URL) bool {
	if resource.FixtureURL(u) {
		return true
	}
	return o.AllowOrigin != nil && o.AllowOrigin(u)
}

type pageState struct {
	url     *url.URL
	state   string
	seq     int
	pending map[int]pendingRequest
	scripts *scriptQueue
	modules map[string]*ekuma.Module
}

type pendingRequest struct {
	cancel context.CancelFunc
	done   func(resource.Response, error)
}

//go:embed application.js
var applicationJS string

func (r *Runtime) installPage(ctx context.Context) error {
	o := r.opts.Page
	if !o.allowsURL(o.URL) {
		return resource.ErrDestination
	}
	r.page = pageState{url: o.URL, state: o.State, pending: make(map[int]pendingRequest), modules: make(map[string]*ekuma.Module)}
	r.sourceURL = o.URL.String()
	s, err := r.vm.ParseScript(ctx, "application.js", applicationJS)
	if err != nil {
		return err
	}
	install, err := s.Evaluate(ctx)
	if err != nil {
		return err
	}
	_, err = install.Invoke(ctx, r.nodeProto, map[string]any{
		"request": r.jsRequest, "abort": r.jsAbort, "parse": parseURL,
		"location": ekuma.Func(func(context.Context, ekuma.Value, []ekuma.Value) (any, error) { return r.page.url.String(), nil }),
		"state":    ekuma.Func(func(context.Context, ekuma.Value, []ekuma.Value) (any, error) { return r.page.state, nil }),
		"change":   r.changeState,
		"go": ekuma.Func(func(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
			if o.Traverse != nil && len(a) > 0 {
				o.Traverse(int(a[0].Int()))
			}
			return ekuma.Undefined(), nil
		}),
		"fields":          r.formFields,
		"value":           controlValue,
		"write":           r.mutator(controlValue),
		"setFlag":         r.mutator(controlFlag),
		"selectedOptions": r.selectedOptions,
		"localStorage":    storageHostBindings(o.LocalStorage),
		"sessionStorage":  storageHostBindings(o.SessionStorage),
		"getCookie": ekuma.Func(func(context.Context, ekuma.Value, []ekuma.Value) (any, error) {
			if o.GetCookie == nil {
				return "", nil
			}
			return o.GetCookie(), nil
		}),
		"setCookie": ekuma.Func(func(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
			if o.SetCookie == nil || len(a) == 0 {
				return ekuma.Undefined(), nil
			}
			_ = o.SetCookie(a[0].String())
			return ekuma.Undefined(), nil
		}),
	})
	return err
}

func storageHostBindings(backend StorageBackend) map[string]any {
	return map[string]any{
		"getItem": ekuma.Func(func(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
			if backend == nil || len(a) == 0 {
				return nil, nil
			}
			v, ok := backend.GetItem(a[0].String())
			if !ok {
				return nil, nil
			}
			return v, nil
		}),
		"setItem": ekuma.Func(func(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
			if backend == nil || len(a) < 2 {
				return ekuma.Undefined(), nil
			}
			if err := backend.SetItem(a[0].String(), a[1].String()); err != nil {
				return nil, err
			}
			return ekuma.Undefined(), nil
		}),
		"removeItem": ekuma.Func(func(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
			if backend == nil || len(a) == 0 {
				return ekuma.Undefined(), nil
			}
			if err := backend.RemoveItem(a[0].String()); err != nil {
				return nil, err
			}
			return ekuma.Undefined(), nil
		}),
		"clear": ekuma.Func(func(context.Context, ekuma.Value, []ekuma.Value) (any, error) {
			if backend == nil {
				return ekuma.Undefined(), nil
			}
			if err := backend.Clear(); err != nil {
				return nil, err
			}
			return ekuma.Undefined(), nil
		}),
		"key": ekuma.Func(func(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
			if backend == nil || len(a) == 0 {
				return nil, nil
			}
			keys := backend.Keys()
			idx := int(a[0].Int())
			if idx < 0 || idx >= len(keys) {
				return nil, nil
			}
			return keys[idx], nil
		}),
		"length": ekuma.Func(func(context.Context, ekuma.Value, []ekuma.Value) (any, error) {
			if backend == nil {
				return 0, nil
			}
			return len(backend.Keys()), nil
		}),
	}
}

func (r *Runtime) Pending() bool { return len(r.page.pending) > 0 }

// Only the owner retains callbacks and enters the VM. Workers post immutable
// response data to the generation which started the request.
func (r *Runtime) request(target *url.URL, method, body string, executable bool, done func(resource.Response, error)) (int, error) {
	o := r.opts.Page
	if !resource.FixtureURL(target) || o.Transport == nil || r.Disposed() {
		return 0, resource.ErrDestination
	}
	if len(r.page.pending) >= 32 {
		return 0, errors.New("too many pending requests")
	}
	r.page.seq++
	id := r.page.seq
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	r.page.pending[id] = pendingRequest{cancel, done}
	q, gen := r.evLoop, r.evLoop.Generation()
	transport, wake := o.Transport, o.Wake
	go func() {
		resp, err := resource.FixtureRequest(ctx, transport, target, method, body, executable)
		if ctx.Err() == context.Canceled {
			return
		}
		if q.Post(gen, func() { r.finishRequest(id, resp, err) }) && wake != nil {
			wake()
		}
	}()
	return id, nil
}

func (r *Runtime) takeRequest(id int) (pendingRequest, bool) {
	op, ok := r.page.pending[id]
	if ok {
		delete(r.page.pending, id)
		op.cancel()
	}
	return op, ok
}

func (r *Runtime) finishRequest(id int, resp resource.Response, err error) bool {
	op, ok := r.takeRequest(id)
	if ok {
		op.done(resp, err)
	}
	return ok
}

func (r *Runtime) jsRequest(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
	if len(a) != 4 || a[3].Type() != ekuma.TypeFunction {
		return nil, errors.New("invalid request")
	}
	target, err := navigation.Resolve(r.page.url, a[1].String())
	if err != nil {
		return nil, err
	}
	cb := a[3]
	return r.request(target, a[0].String(), a[2].String(), false, func(resp resource.Response, err error) {
		if err != nil {
			r.invokeCallback(cb, "NetworkError")
			return
		}
		headers := map[string]any{}
		for _, h := range []string{"Content-Type", "Content-Length", "Cache-Control", "Expires", "Last-Modified", "Content-Language", "Pragma"} {
			if value := resp.Header.Get(h); value != "" {
				headers[strings.ToLower(h)] = value
			}
		}
		r.invokeCallback(cb, "", map[string]any{"status": resp.Status, "url": resp.URL.String(), "headers": headers, "body": resp.Body})
	})
}

func (r *Runtime) jsAbort(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
	if len(a) > 0 {
		r.takeRequest(int(a[0].Int()))
	}
	return ekuma.Undefined(), nil
}

func parseURL(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
	if len(a) < 1 {
		return nil, errors.New("URL required")
	}
	var u *url.URL
	var err error
	if len(a) > 1 && a[1].String() != "" {
		base, e := navigation.Parse(a[1].String())
		if e != nil {
			return nil, e
		}
		u, err = navigation.Resolve(base, a[0].String())
	} else {
		u, err = navigation.Parse(a[0].String())
	}
	if err != nil {
		return nil, err
	}
	if u.Path == "" {
		u.Path = "/"
	}
	hash, query := "", ""
	if u.Fragment != "" {
		hash = "#" + u.EscapedFragment()
	}
	if u.RawQuery != "" {
		query = "?" + strings.ReplaceAll(u.RawQuery, " ", "%20")
		u.RawQuery = query[1:]
	}
	return map[string]any{"href": u.String(), "origin": u.Scheme + "://" + u.Host, "protocol": u.Scheme + ":", "host": u.Host, "hostname": u.Hostname(), "port": u.Port(), "pathname": u.EscapedPath(), "search": query, "hash": hash}, nil
}

func (r *Runtime) changeState(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
	if len(a) != 3 || r.opts.Page.ChangeState == nil {
		return nil, errors.New("history unavailable")
	}
	target, err := navigation.Resolve(r.page.url, a[0].String())
	if err != nil || !r.opts.Page.allowsURL(target) {
		return nil, resource.ErrDestination
	}
	state := a[1].String()
	if len(state) > 1<<20 {
		return nil, errors.New("history state too large")
	}
	if err := r.opts.Page.ChangeState(target, state, a[2].Bool()); err != nil {
		return nil, err
	}
	r.page.url, r.page.state = target, state
	return ekuma.Undefined(), nil
}

func (r *Runtime) SetLocation(ctx context.Context, u *url.URL, state string, pop bool) error {
	if !r.opts.Page.allowsURL(u) {
		return resource.ErrDestination
	}
	r.page.url, r.page.state = u, state
	if !pop {
		return nil
	}
	_, err := r.DispatchWindow(ctx, &loop.Event{Type: "popstate"})
	return err
}

func (r *Runtime) formFields(_ context.Context, _ ekuma.Value, a []ekuma.Value) (any, error) {
	if len(a) < 1 {
		return nil, errors.New("expected a form")
	}
	form, ok := unwrapNode(a[0])
	if !ok || form.Tag() != "form" {
		return nil, errors.New("expected a form")
	}
	var submitter *document.Node
	if len(a) > 1 && !a[1].IsUndefined() && !a[1].IsNull() {
		submitter, ok = unwrapNode(a[1])
		if !ok || submitter.Form() != form || !submitter.SubmitButton() {
			return nil, errors.New("invalid submitter")
		}
	}
	pairs := []any{}
	for _, f := range form.Fields(submitter) {
		pairs = append(pairs, []any{f.Name, f.Value})
	}
	return pairs, nil
}

func controlFlag(_ context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) == 2 {
		n.SetFlag(args[0].String(), args[1].Bool())
	}
	return ekuma.Undefined(), nil
}

func controlValue(_ context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	if len(args) > 0 {
		n.SetValue(formatJSValue(args[0]))
	}
	return n.Value(), nil
}

func (r *Runtime) selectedOptions(ctx context.Context, this ekuma.Value, _ []ekuma.Value) (any, error) {
	n, err := requireThisNode(this)
	if err != nil {
		return nil, err
	}
	var selected []*document.Node
	for _, opt := range n.Options() {
		if opt.Selected() {
			selected = append(selected, opt)
		}
	}
	return r.wrapNodeSlice(ctx, selected)
}

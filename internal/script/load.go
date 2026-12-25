package script

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/hajimehoshi/ekuma"
	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

type scriptQueue struct {
	blocking, deferred []*scriptJob
	async              int
	ready              bool
	sources            map[string]*moduleSource
	bytes              int
}

type scriptJob struct {
	name, body           string
	module, async, ready bool
	err                  error
	tail                 []continuation
}

type continuation struct {
	parent   *document.Node
	children []*document.Node
}

// Stage later siblings, including those of enclosing elements, so parser
// scripts see only the prefix. Resume by attaching the original nodes, keeping
// all mutations and wrapper identities from the prefix.
func (s *scriptJob) pause(n *document.Node) {
	for ; n != nil; n = n.Parent() {
		var tail continuation
		tail.parent = n.Parent()
		for next := n.NextSibling(); next != nil; next = n.NextSibling() {
			tail.children = append(tail.children, next)
			next.Remove()
		}
		if len(tail.children) > 0 {
			s.tail = append(s.tail, tail)
		}
	}
}

func (r *Runtime) ScriptsDone() bool {
	q := r.page.scripts
	return q == nil || q.ready && q.async == 0
}

// StartDocument runs once on the owning loop. External scripts, module
// dependencies and JS requests all use the same bounded fixture transport.
func (r *Runtime) StartDocument(ctx context.Context, scripts []InlineScript) {
	q := &scriptQueue{sources: make(map[string]*moduleSource)}
	r.page.scripts = q
	r.vm.SetModuleLoader(r.lookupModule)
	var start []func()
	var pauses []func()
	for index, sc := range scripts {
		module := strings.EqualFold(strings.TrimSpace(sc.Type), "module")
		if !module && !isClassicScriptType(sc.Type) {
			continue
		}
		job := &scriptJob{name: r.sourceURL, body: sc.Body, module: module}
		job.async = (sc.external || module) && sc.node.HasAttribute("async")
		switch {
		case job.async:
			q.async++
		case module || (sc.external && sc.node.HasAttribute("defer")):
			q.deferred = append(q.deferred, job)
		default:
			q.blocking = append(q.blocking, job)
			if sc.misplaced || index < len(scripts)-1 {
				pauses = append(pauses, func() { job.pause(sc.node) })
			}
		}
		if !sc.external && !module {
			job.ready = true
			continue
		}
		start = append(start, func() {
			complete := func(err error) {
				job.err, job.ready = err, true
				if job.async {
					r.runJob(ctx, job)
					q.async--
				}
				r.progress(ctx, q)
			}
			if !sc.external {
				job.name += fmt.Sprintf("#inline-%d", index)
				r.preload(job.name, &job.body, complete)
				return
			}
			u, err := navigation.Resolve(r.opts.Page.URL, sc.Src)
			if err != nil || strings.TrimSpace(sc.Src) == "" {
				complete(resource.ErrDestination)
				return
			}
			job.name = u.String()
			if module {
				r.preload(job.name, nil, complete)
				return
			}
			_, err = r.request(u, "GET", "", true, func(resp resource.Response, err error) {
				if err == nil {
					job.name, job.body = resp.URL.String(), resp.Body
				}
				complete(err)
			})
			if err != nil {
				complete(err)
			}
		})
	}
	// Cut from the end so every continuation ends at the next blocking script.
	for i := len(pauses) - 1; i >= 0; i-- {
		pauses[i]()
	}
	for _, fn := range start {
		if !r.Disposed() {
			fn()
		}
	}
	r.progress(ctx, q)
}

func (r *Runtime) progress(ctx context.Context, q *scriptQueue) {
	if q.ready || r.Disposed() {
		return
	}
	for _, list := range []*[]*scriptJob{&q.blocking, &q.deferred} {
		for len(*list) > 0 {
			job := (*list)[0]
			if !job.ready {
				return
			}
			*list = (*list)[1:]
			r.runJob(ctx, job)
			if r.Disposed() {
				return
			}
			for _, tail := range job.tail {
				for _, child := range tail.children {
					if _, err := tail.parent.AppendChild(child); err != nil {
						r.evLoop.ReportError(err)
					}
				}
			}
		}
	}
	q.ready = true
	r.DispatchEvent(ctx, r.doc.Root(), &loop.Event{Type: "DOMContentLoaded", Bubbles: true})
}

func (r *Runtime) runJob(ctx context.Context, job *scriptJob) {
	if r.Disposed() {
		return
	}
	err := job.err
	if err == nil {
		if job.module {
			deadline, cancel := r.executionContext(ctx)
			defer cancel()
			var v ekuma.Value
			v, err = r.page.modules[job.name].Evaluate(deadline)
			if err == nil && v.Type() == ekuma.TypeObject {
				if state, value := v.PromiseState(); state == ekuma.PromiseRejected {
					err = &ekuma.ScriptError{Value: value}
				}
			}
			r.handleVMError(deadline, err)
		} else {
			_, err = r.Eval(ctx, job.name, job.body)
		}
	}
	if err != nil && r.opts.OnDiagnostic != nil {
		r.opts.OnDiagnostic(formatDiagnostic(job.name, err))
	}
}

// A graph walk tracks its own visited set. Concurrent roots share transfers
// and compiled modules, while cycles never wait on themselves.
type moduleSource struct {
	waiting      []func([]string, error)
	dependencies []string
	err          error
	ready        bool
}

func (r *Runtime) preload(name string, inline *string, finish func(error)) {
	visited := map[string]bool{}
	outstanding := 1
	var failed error
	var visit func(string, *string)
	var done func([]string, error)
	visit = func(key string, body *string) {
		if visited[key] || failed != nil {
			return
		}
		visited[key] = true
		outstanding++
		r.loadModule(key, body, done)
	}
	done = func(deps []string, err error) {
		if failed == nil {
			failed = err
		}
		for _, dep := range deps {
			visit(dep, nil)
		}
		outstanding--
		if outstanding == 0 {
			finish(failed)
		}
	}
	visit(name, inline)
	done(nil, nil)
}

func resolveModule(ref, spec string) (string, error) {
	base, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	u, err := navigation.Resolve(base, spec)
	if err != nil || !resource.FixtureURL(u) {
		return "", resource.ErrDestination
	}
	return u.String(), nil
}

func (r *Runtime) loadModule(key string, inline *string, done func([]string, error)) {
	q := r.page.scripts
	if m := q.sources[key]; m != nil {
		if m.ready {
			done(m.dependencies, m.err)
		} else {
			m.waiting = append(m.waiting, done)
		}
		return
	}
	if len(q.sources) >= 32 {
		done(nil, errors.New("module count limit exceeded"))
		return
	}
	m := &moduleSource{waiting: []func([]string, error){done}}
	q.sources[key] = m
	received := func(resp resource.Response, err error) {
		if err == nil {
			q.bytes += len(resp.Body)
			if q.bytes > 16<<20 {
				err = errors.New("module byte limit exceeded")
			} else {
				m.dependencies, err = r.compileModule(key, resp)
			}
		}
		m.ready, m.err = true, err
		for _, callback := range m.waiting {
			callback(m.dependencies, err)
		}
		m.waiting = nil
	}
	u, err := navigation.Parse(key)
	if err == nil && inline != nil {
		received(resource.Response{URL: u, Body: *inline}, nil)
		return
	}
	if err == nil {
		_, err = r.request(u, "GET", "", true, received)
	}
	if err != nil {
		received(resource.Response{}, err)
	}
}

func (r *Runtime) compileModule(key string, resp resource.Response) ([]string, error) {
	name := resp.URL.String()
	tree, err := js.Parse(parse.NewInputString(resp.Body), js.Options{})
	if err != nil {
		return nil, errors.New("invalid module syntax")
	}
	var deps []string
	for _, stmt := range tree.List {
		var raw []byte
		switch x := stmt.(type) {
		case *js.ImportStmt:
			raw = x.Module
		case *js.ExportStmt:
			raw = x.Module
		}
		if len(raw) < 2 {
			continue
		}
		dep, err := resolveModule(name, string(raw[1:len(raw)-1]))
		if err != nil {
			return nil, err
		}
		deps = append(deps, dep)
	}
	ctx, cancel := r.callbackContext()
	defer cancel()
	mod, err := r.vm.ParseModule(ctx, name, resp.Body)
	if err != nil {
		r.handleVMError(ctx, err)
		return nil, err
	}
	r.page.modules[key] = mod
	return deps, nil
}

func (r *Runtime) lookupModule(_ context.Context, req ekuma.ModuleRequest) (*ekuma.Module, error) {
	key, err := resolveModule(req.ReferrerName, req.Specifier)
	if err != nil {
		return nil, err
	}
	mod := r.page.modules[key]
	if mod == nil {
		return nil, errors.New("module was not preloaded")
	}
	return mod, nil
}

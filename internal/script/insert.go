package script

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/hajimehoshi/ekuma"
)

// runInsertedScript runs a script element that code connected to the document,
// which is how sites load most of themselves. Arguments are the element and
// whether the caller set async = false.
func (r *Runtime) runInsertedScript(ctx context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	q := r.page.scripts
	if q == nil || len(args) < 2 || r.Disposed() {
		return ekuma.Undefined(), nil
	}
	n, err := requireThisNode(args[0])
	if err != nil || q.started[n] {
		return ekuma.Undefined(), err
	}
	typ, _ := n.GetAttribute("type")
	module := strings.EqualFold(strings.TrimSpace(typ), "module")
	src, external := n.GetAttribute("src")
	body := n.TextContent()
	// An empty element stays unstarted until it gets a source or some text.
	if !module && (!isClassicScriptType(typ) || n.HasAttribute("nomodule")) || !external && body == "" {
		return ekuma.Undefined(), nil
	}
	q.started[n] = true

	if !external {
		if !r.allowInlineScript(r.documentOriginURL(), InlineScript{Body: body, node: n}) {
			r.report(r.sourceURL, policy.ErrCSPBlocked)
			return ekuma.Undefined(), nil
		}
		if !module {
			r.runNested(ctx, r.sourceURL, body, n)
			return ekuma.Undefined(), nil
		}
	}

	job := &scriptJob{name: r.sourceURL, body: body, module: module, node: n, dynamic: true}
	ordered := args[1].Bool()
	if ordered {
		q.ordered = append(q.ordered, job)
	}
	q.async++
	finished := false
	complete := func(err error) {
		if finished {
			return
		}
		finished = true
		job.err, job.ready = err, true
		if !ordered {
			r.finishInserted(job)
			return
		}
		for len(q.ordered) > 0 && q.ordered[0].ready && !r.Disposed() {
			next := q.ordered[0]
			q.ordered = q.ordered[1:]
			r.finishInserted(next)
		}
	}
	// Completion must never run inside the call that inserted the element.
	fail := func(err error) { r.evLoop.SetTimeout(0, func() { complete(err) }) }

	base := r.documentBaseURL()
	if !external {
		q.inline++
		job.name = fmt.Sprintf("%s#inserted-%d", r.sourceURL, q.inline)
		r.evLoop.SetTimeout(0, func() { r.preload(job.name, &job.body, policy.CredentialsSameOrigin, complete) })
		return ekuma.Undefined(), nil
	}
	u, err := navigation.Resolve(base, src)
	if err != nil || strings.TrimSpace(src) == "" {
		fail(resource.ErrDestination)
		return ekuma.Undefined(), nil
	}
	job.name = u.String()
	if module {
		_, creds, _ := scriptCORSOptions(n, true)
		r.evLoop.SetTimeout(0, func() { r.preload(job.name, nil, creds, complete) })
		return ekuma.Undefined(), nil
	}
	q.external++
	if q.external > maxExternalClassicScripts {
		fail(errors.New("external script count limit exceeded"))
		return ekuma.Undefined(), nil
	}
	received := func(resp resource.Response, err error) {
		if err == nil {
			if q.bytes += len(resp.Body); q.bytes > maxDocumentScriptBytes {
				err = errors.New("script byte limit exceeded")
			} else {
				job.body = resp.Body
				if resp.URL != nil {
					job.name = resp.URL.String()
				}
			}
		}
		complete(err)
	}
	if r.opts.Page.Router != nil && r.opts.Page.Session != nil {
		mode, creds, opaque := scriptCORSOptions(n, false)
		_, err = r.requestBroker(u, "GET", "", policy.ResourceScript, mode, creds, opaque, received)
	} else {
		_, err = r.request(u, "GET", "", true, received)
	}
	if err != nil {
		fail(err)
	}
	return ekuma.Undefined(), nil
}

// Scripts that arrive as markup (innerHTML and friends) never run.
func (r *Runtime) markScriptsStarted(n *document.Node) { r.markNewScripts(n, nil) }

func (r *Runtime) markNewScripts(n *document.Node, before map[*document.Node]bool) {
	if r.page.scripts == nil {
		return
	}
	for script := range scriptsUnder(n) {
		if !before[script] {
			r.page.scripts.started[script] = true
		}
	}
}

func scriptsUnder(n *document.Node) map[*document.Node]bool {
	found := map[*document.Node]bool{}
	var walk func(*document.Node)
	walk = func(n *document.Node) {
		if n == nil {
			return
		}
		if n.Tag() == "script" {
			found[n] = true
		}
		for _, c := range n.ChildNodes() {
			walk(c)
		}
	}
	walk(n)
	return found
}

// onParsed keeps the function that upgrades markup the parser attaches.
func (r *Runtime) onParsed(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) > 0 {
		r.parsedHook = args[0]
	}
	return ekuma.Undefined(), nil
}

// upgradeParsed connects custom elements in parser-attached markup, as a
// browser does while parsing, before any later script runs.
func (r *Runtime) upgradeParsed(ctx context.Context, n *document.Node) {
	if r.Disposed() || r.parsedHook.IsUndefined() {
		return
	}
	ctx, cancel := r.executionContext(ctx)
	defer cancel()
	wrapper, err := r.wrapNode(ctx, n)
	if err == nil {
		_, err = r.parsedHook.Invoke(ctx, wrapper)
	}
	if err != nil {
		r.handleVMError(ctx, err)
		r.report(r.sourceURL, err)
	}
}

// onRendered keeps the function that re-checks layout observers.
func (r *Runtime) onRendered(_ context.Context, _ ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) > 0 {
		r.renderedHook = args[0]
	}
	return ekuma.Undefined(), nil
}

// DidRender tells the page that a new layout exists.
func (r *Runtime) DidRender(ctx context.Context) {
	if r.Disposed() || r.renderedHook.IsUndefined() {
		return
	}
	ctx, cancel := r.executionContext(ctx)
	defer cancel()
	if _, err := r.renderedHook.Invoke(ctx); err != nil {
		r.handleVMError(ctx, err)
		r.report(r.sourceURL, err)
	}
}

// finishInserted runs a fetched script and tells its element how it went. A
// script that throws still loaded; only a failed fetch or compile is an error.
func (r *Runtime) finishInserted(job *scriptJob) {
	q := r.page.scripts
	ctx, cancel := r.callbackContext()
	defer cancel()
	r.runJob(ctx, job)
	q.async--
	event := "load"
	if job.err != nil {
		event = "error"
	}
	if !r.Disposed() {
		if _, err := r.DispatchEvent(ctx, job.node, &loop.Event{Type: event}); err != nil {
			r.evLoop.ReportError(err)
		}
	}
}

// runNested evaluates an inline script while the inserting script is still on
// the stack, so microtasks wait for the outer one.
func (r *Runtime) runNested(ctx context.Context, name, body string, n *document.Node) {
	previous := r.currentScript
	r.currentScript = n
	defer func() { r.currentScript = previous }()
	s, err := r.vm.ParseScript(ctx, name, body)
	if err == nil {
		_, err = s.Evaluate(ctx)
	}
	if err != nil {
		r.handleVMError(ctx, err)
		r.report(name, err)
	}
}

func (r *Runtime) report(name string, err error) {
	if r.opts.OnDiagnostic != nil {
		r.opts.OnDiagnostic(formatDiagnostic(name, err))
	}
}

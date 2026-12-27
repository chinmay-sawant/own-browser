package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/hajimehoshi/ekuma"
	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

const (
	maxExternalClassicScripts = 512
	maxDocumentScriptBytes    = 64 << 20
)

type scriptQueue struct {
	blocking, deferred []*scriptJob
	async              int
	parsed, ready      bool
	sources            map[string]*moduleSource
	// Script elements that have run or are loading, and the counters they
	// share with the parser's scripts.
	started          map[*document.Node]bool
	ordered          []*scriptJob
	external, inline int
	bytes            int
}

type scriptJob struct {
	name, body           string
	module, async, ready bool
	err                  error
	tail                 []continuation
	node                 *document.Node
	dynamic              bool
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
// dependencies and JS requests route through the configured broker ResourceRouter
// (for remote documents) or the bounded fixture transport (for embedded fixtures).
func (r *Runtime) StartDocument(ctx context.Context, scripts []InlineScript) {
	q := &scriptQueue{sources: make(map[string]*moduleSource), started: make(map[*document.Node]bool)}
	r.page.scripts = q
	if r.page.importMap == nil {
		r.page.importMap = make(map[string]string)
	}
	r.vm.SetModuleLoader(r.lookupModule)
	r.vm.SetImportMeta(func(_ context.Context, m *ekuma.Module) map[string]any {
		if m == nil {
			return nil
		}
		return map[string]any{"url": m.Name()}
	})

	baseURL := r.documentBaseURL()
	docURL := r.documentOriginURL()

	var start []func()
	var pauses []func()
	for _, sc := range scripts {
		if sc.node != nil {
			q.started[sc.node] = true
		}
	}
	for index, sc := range scripts {
		trimmedType := strings.TrimSpace(sc.Type)
		if strings.EqualFold(trimmedType, "importmap") {
			if !sc.external {
				r.parseImportMap(sc.Body, baseURL)
			}
			continue
		}
		module := strings.EqualFold(trimmedType, "module")
		if !module && !isClassicScriptType(sc.Type) {
			continue
		}
		if !module && sc.node != nil && sc.node.HasAttribute("nomodule") {
			continue
		}
		if !sc.external && !r.allowInlineScript(docURL, sc) {
			if r.opts.OnDiagnostic != nil {
				r.opts.OnDiagnostic(formatDiagnostic(r.sourceURL, policy.ErrCSPBlocked))
			}
			continue
		}
		job := &scriptJob{name: r.sourceURL, body: sc.Body, module: module, node: sc.node}
		job.async = (sc.external || module) && sc.node != nil && sc.node.HasAttribute("async")
		switch {
		case job.async:
			q.async++
		case module || (sc.external && sc.node != nil && sc.node.HasAttribute("defer")):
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
		sc := sc
		index := index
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
				inlineBase := r.sourceURL
				if baseURL != nil {
					inlineBase = baseURL.String()
				}
				job.name = fmt.Sprintf("%s#inline-%d", inlineBase, index)
				_, creds, _ := scriptCORSOptions(sc.node, true)
				r.preload(job.name, &job.body, creds, complete)
				return
			}
			u, err := navigation.Resolve(baseURL, sc.Src)
			if err != nil || strings.TrimSpace(sc.Src) == "" {
				complete(resource.ErrDestination)
				return
			}
			job.name = u.String()
			if module {
				_, creds, _ := scriptCORSOptions(sc.node, true)
				r.preload(job.name, nil, creds, complete)
				return
			}
			q.external++
			if q.external > maxExternalClassicScripts {
				complete(errors.New("external script count limit exceeded"))
				return
			}
			onClassic := func(resp resource.Response, err error) {
				if err == nil {
					q.bytes += len(resp.Body)
					if q.bytes > maxDocumentScriptBytes {
						err = errors.New("script byte limit exceeded")
					} else {
						if resp.URL != nil {
							job.name = resp.URL.String()
						}
						job.body = resp.Body
					}
				}
				complete(err)
			}
			if r.opts.Page.Router != nil && r.opts.Page.Session != nil {
				mode, creds, allowOpaque := scriptCORSOptions(sc.node, false)
				_, err = r.requestBroker(u, "GET", "", policy.ResourceScript, mode, creds, allowOpaque, onClassic)
			} else {
				_, err = r.request(u, "GET", "", true, onClassic)
			}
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

func (r *Runtime) documentOriginURL() *url.URL {
	if r.opts.Page.Session != nil && r.opts.Page.Session.OriginURL != nil {
		return r.opts.Page.Session.OriginURL
	}
	return r.opts.Page.URL
}

func (r *Runtime) allowInlineScript(docURL *url.URL, sc InlineScript) bool {
	if r.opts.Page.Session == nil || r.opts.Page.Session.CSP == nil {
		return true
	}
	var nonce string
	if sc.node != nil {
		nonce, _ = sc.node.GetAttribute("nonce")
	}
	return r.opts.Page.Session.CSP.AllowInlineScript(docURL, nonce, sc.Body)
}

func (r *Runtime) documentBaseURL() *url.URL {
	docURL := r.opts.Page.URL
	if docURL == nil || r.doc == nil || r.doc.Root() == nil {
		return docURL
	}
	var found string
	var hasBase bool
	var walk func(n *document.Node)
	walk = func(n *document.Node) {
		if hasBase {
			return
		}
		for _, c := range n.ChildNodes() {
			if hasBase {
				return
			}
			if c.Type() != document.ElementNode || c.Inert() {
				continue
			}
			if c.Tag() == "base" {
				if href, ok := c.GetAttribute("href"); ok {
					found = href
					hasBase = true
					return
				}
			}
			walk(c)
		}
	}
	walk(r.doc.Root())
	if !hasBase || strings.TrimSpace(found) == "" {
		return docURL
	}
	resolved, err := navigation.Resolve(docURL, found)
	if err != nil || (resolved.Scheme != "http" && resolved.Scheme != "https") {
		return docURL
	}
	if r.opts.Page.Session != nil && r.opts.Page.Session.CSP != nil {
		if !r.opts.Page.Session.CSP.AllowBaseURI(r.documentOriginURL(), resolved) {
			return docURL
		}
	}
	return resolved
}

func (r *Runtime) parseImportMap(body string, baseURL *url.URL) {
	if baseURL == nil {
		return
	}
	var parsed struct {
		Imports map[string]string `json:"imports"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		if r.opts.OnDiagnostic != nil {
			r.opts.OnDiagnostic(formatDiagnostic(r.sourceURL, fmt.Errorf("invalid importmap: %w", err)))
		}
		return
	}
	for spec, target := range parsed.Imports {
		if spec == "" || strings.TrimSpace(target) == "" {
			continue
		}
		resolved, err := navigation.Resolve(baseURL, target)
		if err != nil {
			continue
		}
		resolvedStr := resolved.String()
		if strings.HasSuffix(spec, "/") && !strings.HasSuffix(resolvedStr, "/") {
			continue
		}
		r.page.importMap[spec] = resolvedStr
	}
}

func scriptCORSOptions(node *document.Node, isModule bool) (policy.CORSMode, policy.CredentialsMode, bool) {
	hasCORS := node != nil && node.HasAttribute("crossorigin")
	val := ""
	if hasCORS {
		raw, _ := node.GetAttribute("crossorigin")
		val = strings.ToLower(strings.TrimSpace(raw))
	}
	if isModule {
		if hasCORS && val == "use-credentials" {
			return policy.CORSModeCORS, policy.CredentialsInclude, false
		}
		return policy.CORSModeCORS, policy.CredentialsOmit, false
	}
	if hasCORS {
		if val == "use-credentials" {
			return policy.CORSModeCORS, policy.CredentialsInclude, false
		}
		return policy.CORSModeCORS, policy.CredentialsSameOrigin, false
	}
	return policy.CORSModeNoCORS, policy.CredentialsSameOrigin, true
}

func (r *Runtime) progress(ctx context.Context, q *scriptQueue) {
	if q.ready || r.Disposed() {
		return
	}
	for i, list := range []*[]*scriptJob{&q.blocking, &q.deferred} {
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
						continue
					}
					r.upgradeParsed(ctx, child)
				}
			}
		}
		if i == 0 {
			q.parsed = true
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
			r.currentScript = job.node
			_, err = r.Eval(ctx, job.name, job.body)
			r.currentScript = nil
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

func (r *Runtime) preload(name string, inline *string, creds policy.CredentialsMode, finish func(error)) {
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
		r.loadModule(key, body, creds, done)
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

func (r *Runtime) validateModuleURL(u *url.URL) (string, error) {
	if u == nil {
		return "", resource.ErrDestination
	}
	if r.opts.Page.Router != nil {
		scheme := strings.ToLower(u.Scheme)
		if (scheme != "http" && scheme != "https") || u.Host == "" {
			return "", resource.ErrDestination
		}
		return u.String(), nil
	}
	if !resource.FixtureURL(u) {
		return "", resource.ErrDestination
	}
	return u.String(), nil
}

func isURLOrRelativeSpecifier(spec string) bool {
	if strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") || strings.HasPrefix(spec, "/") {
		return true
	}
	lower := strings.ToLower(spec)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func (r *Runtime) resolveModule(ref, spec string) (string, error) {
	if len(r.page.importMap) > 0 {
		if mapped, ok := r.page.importMap[spec]; ok {
			u, err := navigation.Parse(mapped)
			if err != nil {
				return "", resource.ErrDestination
			}
			return r.validateModuleURL(u)
		}
		bestPrefix := ""
		bestTarget := ""
		for prefix, target := range r.page.importMap {
			if strings.HasSuffix(prefix, "/") && strings.HasPrefix(spec, prefix) && len(prefix) > len(bestPrefix) {
				bestPrefix = prefix
				bestTarget = target
			}
		}
		if bestPrefix != "" {
			u, err := navigation.Parse(bestTarget + spec[len(bestPrefix):])
			if err != nil {
				return "", resource.ErrDestination
			}
			return r.validateModuleURL(u)
		}
	}
	if !isURLOrRelativeSpecifier(spec) {
		return "", resource.ErrDestination
	}
	base, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	u, err := navigation.Resolve(base, spec)
	if err != nil {
		return "", resource.ErrDestination
	}
	return r.validateModuleURL(u)
}

func (r *Runtime) loadModule(key string, inline *string, creds policy.CredentialsMode, done func([]string, error)) {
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
			if q.bytes > maxDocumentScriptBytes {
				err = errors.New("module byte limit exceeded")
			} else {
				m.dependencies, err = r.compileModule(key, resp)
				if err == nil && resp.URL != nil {
					finalName := resp.URL.String()
					if finalName != "" && finalName != key && q.sources[finalName] == nil {
						q.sources[finalName] = m
					}
				}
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
		if r.opts.Page.Router != nil && r.opts.Page.Session != nil {
			_, err = r.requestBroker(u, "GET", "", policy.ResourceScript, policy.CORSModeCORS, creds, false, received)
		} else {
			_, err = r.request(u, "GET", "", true, received)
		}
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
		dep, err := r.resolveModule(name, string(raw[1:len(raw)-1]))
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
	if name != "" && name != key {
		r.page.modules[name] = mod
	}
	return deps, nil
}

func (r *Runtime) lookupModule(_ context.Context, req ekuma.ModuleRequest) (*ekuma.Module, error) {
	key, err := r.resolveModule(req.ReferrerName, req.Specifier)
	if err != nil {
		return nil, err
	}
	mod := r.page.modules[key]
	if mod == nil {
		return nil, errors.New("module was not preloaded")
	}
	return mod, nil
}

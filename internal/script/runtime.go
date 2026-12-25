package script

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/document"
	"github.com/chinmay-sawant/own-browser/internal/loop"
	"github.com/hajimehoshi/ekuma"
)

const (
	defaultConsoleMaxLen     = 512
	defaultConsoleMaxEntries = 256
	defaultScriptTimeout     = 5 * time.Second
)

// EvaluateExpression runs a standalone JavaScript expression in a fresh,
// isolated ekuma.VM with the provided context deadline and returns its string
// representation.
func EvaluateExpression(ctx context.Context, name, src string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var vm ekuma.VM
	s, err := vm.ParseScript(ctx, name, src)
	if err != nil {
		return "", err
	}
	v, err := s.Evaluate(ctx)
	if err != nil {
		return "", err
	}
	return formatJSValue(v), nil
}

// Diagnostic describes a script parse, runtime, or policy error without
// including raw script source text.
type Diagnostic struct {
	URL     string
	Line    int
	Message string
}

// InlineScript represents a <script> block extracted from a document.
type InlineScript struct {
	Type string
	Src  string
	Body string
}

// ExtractScripts walks doc in tree order and returns all non-inert <script>
// elements as InlineScript entries.
func ExtractScripts(doc *document.Document) []InlineScript {
	if doc == nil {
		return nil
	}
	var out []InlineScript
	var walk func(n *document.Node)
	walk = func(n *document.Node) {
		for _, c := range n.ChildNodes() {
			if c.Type() == document.ElementNode && c.Tag() == "script" {
				if !c.Inert() {
					typ, _ := c.GetAttribute("type")
					src, _ := c.GetAttribute("src")
					out = append(out, InlineScript{
						Type: typ,
						Src:  src,
						Body: c.TextContent(),
					})
				}
				continue
			}
			if c.Type() == document.ElementNode {
				walk(c)
			}
		}
	}
	walk(doc.Root())
	return out
}

// ConsoleLog is a bounded, concurrency-safe sink for console.log output.
type ConsoleLog struct {
	mu         sync.Mutex
	maxLen     int
	maxEntries int
	entries    []string
}

// NewConsoleLog creates a ConsoleLog with bounded entry count and per-message
// byte length. Non-positive values fall back to defaults (256 entries, 512 bytes).
func NewConsoleLog(maxEntries, maxLen int) *ConsoleLog {
	if maxEntries <= 0 {
		maxEntries = defaultConsoleMaxEntries
	}
	if maxLen <= 0 {
		maxLen = defaultConsoleMaxLen
	}
	return &ConsoleLog{
		maxLen:     maxLen,
		maxEntries: maxEntries,
	}
}

// Append truncates msg to the configured byte bound and appends it to the log,
// dropping the oldest entry if the log is at capacity.
func (c *ConsoleLog) Append(msg string) {
	msg = truncateMessage(msg, c.maxLen)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= c.maxEntries {
		copy(c.entries, c.entries[1:])
		c.entries[len(c.entries)-1] = msg
		return
	}
	c.entries = append(c.entries, msg)
}

// Entries returns a copy of all logged messages in chronological order.
func (c *ConsoleLog) Entries() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.entries))
	copy(out, c.entries)
	return out
}

// Len returns the number of currently stored log entries.
func (c *ConsoleLog) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Clear removes all stored log entries.
func (c *ConsoleLog) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = c.entries[:0]
}

func truncateMessage(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	const marker = "..."
	if maxBytes <= len(marker) {
		return s[:maxBytes]
	}
	cut := maxBytes - len(marker)
	// Avoid splitting a multi-byte UTF-8 rune.
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + marker
}

// Options configures a script Runtime.
type Options struct {
	ScriptTimeout  time.Duration
	MaxConsoleLogs int
	MaxConsoleLen  int
	OnDiagnostic   func(Diagnostic)
}

type listenerSlot struct {
	id uint64
	fn ekuma.Value
}

// Runtime owns a single-document ekuma.VM, DOM wrapper identity table, console
// sink, and bindings to the document's event loop and listener registry.
//
// Like ekuma.VM and loop.Loop, execution methods are single-owner (must not be
// called concurrently from multiple goroutines). Disposed() is safe for
// concurrent reads.
type Runtime struct {
	vm      *ekuma.VM
	doc     *document.Document
	evLoop  *loop.Loop
	reg     *loop.ListenerRegistry
	console *ConsoleLog
	opts    Options

	objectCreate ekuma.Value
	nodeProto    ekuma.Value

	tableMu        sync.Mutex
	wrappers       map[document.NodeKey]ekuma.Value
	listeners      []listenerSlot
	nextListenerID uint64

	activeCtx context.Context
	disposed  atomic.Bool
}

// NewRuntime creates a fresh ekuma.VM bound to doc, evLoop, and reg.
// It rejects untrusted capabilities with ErrUntrustedScript before allocating
// any VM.
func NewRuntime(
	cap TrustedCapability,
	doc *document.Document,
	evLoop *loop.Loop,
	reg *loop.ListenerRegistry,
	policy *TrustPolicy,
	opts Options,
) (*Runtime, error) {
	if !cap.Trusted() {
		return nil, ErrUntrustedScript
	}
	if doc == nil {
		doc = document.New()
	}
	if evLoop == nil {
		evLoop = loop.New(1, nil)
	}
	if reg == nil {
		reg = loop.NewListenerRegistry()
	}

	vm := new(ekuma.VM)
	policy.recordVMCreation()

	r := &Runtime{
		vm:        vm,
		doc:       doc,
		evLoop:    evLoop,
		reg:       reg,
		console:   NewConsoleLog(opts.MaxConsoleLogs, opts.MaxConsoleLen),
		opts:      opts,
		wrappers:  make(map[document.NodeKey]ekuma.Value),
		activeCtx: context.Background(),
	}

	if err := r.installGlobals(context.Background()); err != nil {
		r.Dispose()
		return nil, fmt.Errorf("script: install globals: %w", err)
	}
	return r, nil
}

// Console returns the Runtime's bounded console log.
func (r *Runtime) Console() *ConsoleLog { return r.console }

// Document returns the authoritative DOM document bound to this Runtime.
func (r *Runtime) Document() *document.Document { return r.doc }

// Loop returns the event loop bound to this Runtime.
func (r *Runtime) Loop() *loop.Loop { return r.evLoop }

// Registry returns the DOM event listener registry bound to this Runtime.
func (r *Runtime) Registry() *loop.ListenerRegistry { return r.reg }

// Disposed reports whether this Runtime has been disposed or discarded after
// cancellation. Safe for concurrent use.
func (r *Runtime) Disposed() bool { return r.disposed.Load() }

// Dispose marks the Runtime unusable, tears down the bound event loop, clears
// registered listeners, and releases wrapper and callback references so
// detached callbacks can never run.
func (r *Runtime) Dispose() {
	r.disposed.Store(true)
	if r.evLoop != nil {
		r.evLoop.Dispose()
	}
	if r.reg != nil {
		r.reg.Clear()
	}
	r.tableMu.Lock()
	clear(r.wrappers)
	r.listeners = nil
	r.tableMu.Unlock()
}

func (r *Runtime) installGlobals(ctx context.Context) error {
	global := r.vm.Global()

	// Install console.log.
	consoleObj := r.vm.ValueOf(map[string]any{
		"log": ekuma.Func(func(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
			if r.Disposed() {
				return ekuma.Undefined(), nil
			}
			parts := make([]string, len(args))
			for i, a := range args {
				parts[i] = formatJSValue(a)
			}
			r.console.Append(strings.Join(parts, " "))
			return ekuma.Undefined(), nil
		}),
	})
	if err := global.Set(ctx, "console", consoleObj); err != nil {
		return err
	}

	// Install timer, microtask, and animation frame scheduling globals.
	if err := global.Set(ctx, "queueMicrotask", r.vm.FuncOf("queueMicrotask", r.jsQueueMicrotask)); err != nil {
		return err
	}
	if err := global.Set(ctx, "setTimeout", r.vm.FuncOf("setTimeout", r.jsSetTimeout)); err != nil {
		return err
	}
	if err := global.Set(ctx, "clearTimeout", r.vm.FuncOf("clearTimeout", r.jsClearTimeout)); err != nil {
		return err
	}
	if err := global.Set(ctx, "setInterval", r.vm.FuncOf("setInterval", r.jsSetInterval)); err != nil {
		return err
	}
	if err := global.Set(ctx, "clearInterval", r.vm.FuncOf("clearInterval", r.jsClearInterval)); err != nil {
		return err
	}
	if err := global.Set(ctx, "requestAnimationFrame", r.vm.FuncOf("requestAnimationFrame", r.jsRequestAnimationFrame)); err != nil {
		return err
	}
	if err := global.Set(ctx, "cancelAnimationFrame", r.vm.FuncOf("cancelAnimationFrame", r.jsCancelAnimationFrame)); err != nil {
		return err
	}

	// Install DOM prototype and document object.
	return r.installDOM(ctx, global)
}

func formatJSValue(v ekuma.Value) string {
	switch v.Type() {
	case ekuma.TypeUndefined:
		return "undefined"
	case ekuma.TypeNull:
		return "null"
	case ekuma.TypeBoolean:
		if v.Bool() {
			return "true"
		}
		return "false"
	case ekuma.TypeNumber:
		f := v.Float()
		switch {
		case math.IsNaN(f):
			return "NaN"
		case math.IsInf(f, 1):
			return "Infinity"
		case math.IsInf(f, -1):
			return "-Infinity"
		case f == 0:
			return "0"
		default:
			return strconv.FormatFloat(f, 'g', -1, 64)
		}
	case ekuma.TypeString:
		return v.String()
	case ekuma.TypeBigInt:
		if bi := v.BigInt(); bi != nil {
			return bi.String()
		}
		return "0"
	case ekuma.TypeSymbol:
		return v.String()
	case ekuma.TypeFunction:
		return "[Function]"
	case ekuma.TypeObject:
		return "[Object]"
	default:
		return "[Value]"
	}
}

func (r *Runtime) jsQueueMicrotask(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if r.Disposed() {
		return ekuma.Undefined(), nil
	}
	if len(args) < 1 || args[0].Type() != ekuma.TypeFunction {
		return nil, errors.New("queueMicrotask requires a function callback")
	}
	cb := args[0]
	r.evLoop.QueueMicrotask(func() {
		r.invokeCallback(cb)
	})
	return ekuma.Undefined(), nil
}

func (r *Runtime) jsSetTimeout(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if r.Disposed() {
		return 0, nil
	}
	if len(args) < 1 || args[0].Type() != ekuma.TypeFunction {
		return nil, errors.New("setTimeout requires a function callback")
	}
	cb := args[0]
	delay := parseDelayMs(args, 1)
	id := r.evLoop.SetTimeout(delay, func() {
		r.invokeCallback(cb)
	})
	return int(id), nil
}

func (r *Runtime) jsClearTimeout(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) >= 1 && args[0].Type() == ekuma.TypeNumber {
		if id := args[0].Int(); id > 0 {
			r.evLoop.ClearTimeout(loop.TimerID(id))
		}
	}
	return ekuma.Undefined(), nil
}

func (r *Runtime) jsSetInterval(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if r.Disposed() {
		return 0, nil
	}
	if len(args) < 1 || args[0].Type() != ekuma.TypeFunction {
		return nil, errors.New("setInterval requires a function callback")
	}
	cb := args[0]
	delay := parseDelayMs(args, 1)
	id := r.evLoop.SetInterval(delay, func() {
		r.invokeCallback(cb)
	})
	return int(id), nil
}

func (r *Runtime) jsClearInterval(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) >= 1 && args[0].Type() == ekuma.TypeNumber {
		if id := args[0].Int(); id > 0 {
			r.evLoop.ClearInterval(loop.TimerID(id))
		}
	}
	return ekuma.Undefined(), nil
}

func (r *Runtime) jsRequestAnimationFrame(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if r.Disposed() {
		return 0, nil
	}
	if len(args) < 1 || args[0].Type() != ekuma.TypeFunction {
		return nil, errors.New("requestAnimationFrame requires a function callback")
	}
	cb := args[0]
	id := r.evLoop.RequestAnimationFrame(func(ts time.Time) {
		ms := float64(r.evLoop.Elapsed(ts)) / float64(time.Millisecond)
		r.invokeCallback(cb, ms)
	})
	return int(id), nil
}

func (r *Runtime) jsCancelAnimationFrame(ctx context.Context, this ekuma.Value, args []ekuma.Value) (any, error) {
	if len(args) >= 1 && args[0].Type() == ekuma.TypeNumber {
		if id := args[0].Int(); id > 0 {
			r.evLoop.CancelAnimationFrame(loop.FrameID(id))
		}
	}
	return ekuma.Undefined(), nil
}

func parseDelayMs(args []ekuma.Value, idx int) time.Duration {
	if idx >= len(args) {
		return 0
	}
	v := args[idx]
	if v.Type() != ekuma.TypeNumber {
		return 0
	}
	f := v.Float()
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0
	}
	return time.Duration(f * float64(time.Millisecond))
}

func (r *Runtime) invokeCallback(cb ekuma.Value, args ...any) {
	if r.Disposed() {
		return
	}
	ctx, cancel := r.callbackContext()
	defer cancel()

	_, err := cb.Invoke(ctx, args...)
	if err != nil {
		r.handleVMError(ctx, err)
		diag := formatDiagnostic("", err)
		if r.opts.OnDiagnostic != nil {
			r.opts.OnDiagnostic(diag)
		}
		r.evLoop.ReportError(err)
	}
}

func (r *Runtime) callbackContext() (context.Context, context.CancelFunc) {
	base := r.activeCtx
	if base == nil {
		base = context.Background()
	}
	if _, hasDeadline := base.Deadline(); !hasDeadline {
		timeout := r.opts.ScriptTimeout
		if timeout <= 0 {
			timeout = defaultScriptTimeout
		}
		return context.WithTimeout(base, timeout)
	}
	return base, func() {}
}

// Eval parses and evaluates a classic script in this Runtime's VM under ctx.
// If ctx cancels or times out during execution, the Runtime is marked disposed
// so its VM is discarded and never reused.
func (r *Runtime) Eval(ctx context.Context, name, src string) (string, error) {
	if r.Disposed() {
		return "", ErrDisposed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	prev := r.activeCtx
	r.activeCtx = ctx
	defer func() { r.activeCtx = prev }()

	s, err := r.vm.ParseScript(ctx, name, src)
	if err != nil {
		r.handleVMError(ctx, err)
		return "", err
	}
	val, err := s.Evaluate(ctx)
	if err != nil {
		r.handleVMError(ctx, err)
		return "", err
	}
	if !r.Disposed() {
		r.evLoop.DrainMicrotasks()
	}
	return formatJSValue(val), nil
}

// RunClassicScripts executes inline classic scripts in document order with a
// per-script deadline. Unsupported module or external scripts are rejected
// visibly with a Diagnostic. Ordinary JavaScript exceptions are converted to a
// Diagnostic and do not prevent subsequent independent scripts from running.
// If ctx cancels or times out, the Runtime is marked disposed and execution
// stops immediately.
func (r *Runtime) RunClassicScripts(ctx context.Context, sourceURL string, scripts []InlineScript) []Diagnostic {
	if ctx == nil {
		ctx = context.Background()
	}
	var diags []Diagnostic
	record := func(d Diagnostic) {
		diags = append(diags, d)
		if r.opts.OnDiagnostic != nil {
			r.opts.OnDiagnostic(d)
		}
	}

	for _, sc := range scripts {
		if r.Disposed() {
			record(Diagnostic{
				URL:     sourceURL,
				Message: ErrDisposed.Error(),
			})
			break
		}
		if strings.TrimSpace(sc.Src) != "" {
			record(Diagnostic{
				URL:     sourceURL,
				Message: "unsupported external script src",
			})
			continue
		}
		if !isClassicScriptType(sc.Type) {
			record(Diagnostic{
				URL:     sourceURL,
				Message: fmt.Sprintf("unsupported script type %q", strings.TrimSpace(sc.Type)),
			})
			continue
		}

		scriptCtx := ctx
		var cancel context.CancelFunc = func() {}
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			timeout := r.opts.ScriptTimeout
			if timeout <= 0 {
				timeout = defaultScriptTimeout
			}
			scriptCtx, cancel = context.WithTimeout(ctx, timeout)
		}

		_, err := r.Eval(scriptCtx, sourceURL, sc.Body)
		cancel()
		if err != nil {
			record(formatDiagnostic(sourceURL, err))
			if r.Disposed() {
				break
			}
		}
	}
	return diags
}

func isClassicScriptType(raw string) bool {
	t := strings.ToLower(strings.TrimSpace(raw))
	switch t {
	case "", "text/javascript", "application/javascript", "text/ecmascript", "application/ecmascript":
		return true
	default:
		return false
	}
}

// DispatchClick builds the root-to-target NodeID path for target, dispatches a
// cancelable bubbling "click" event through the bound event loop, and drains
// microtasks. Returns !ev.DefaultPrevented().
func (r *Runtime) DispatchClick(ctx context.Context, target *document.Node) (bool, error) {
	ev := &loop.Event{
		Type:       "click",
		Bubbles:    true,
		Cancelable: true,
	}
	return r.DispatchEvent(ctx, target, ev)
}

// DispatchEvent dispatches ev along the root-to-target path of target through
// the bound event loop and drains microtasks.
func (r *Runtime) DispatchEvent(ctx context.Context, target *document.Node, ev *loop.Event) (bool, error) {
	if r.Disposed() {
		return false, ErrDisposed
	}
	if target == nil || ev == nil {
		return true, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	path := buildEventPath(target)

	prev := r.activeCtx
	r.activeCtx = ctx
	defer func() { r.activeCtx = prev }()

	notPrevented := r.evLoop.DispatchEvent(r.reg, path, ev)
	if r.Disposed() {
		if ctx.Err() != nil {
			return notPrevented, ctx.Err()
		}
		return notPrevented, ErrDisposed
	}
	return notPrevented, nil
}

func buildEventPath(target *document.Node) []loop.NodeID {
	var rev []loop.NodeID
	for cur := target; cur != nil; cur = cur.Parent() {
		rev = append(rev, loop.NodeID(cur.Key().Serial))
	}
	// Reverse to root-to-target order.
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func (r *Runtime) handleVMError(ctx context.Context, err error) {
	if err == nil {
		return
	}
	var internalErr *ekuma.InternalError
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &internalErr) ||
		(ctx != nil && ctx.Err() != nil) {
		r.Dispose()
	}
}

func formatDiagnostic(sourceURL string, err error) Diagnostic {
	if err == nil {
		return Diagnostic{URL: sourceURL}
	}
	var synErr *ekuma.SyntaxError
	if errors.As(err, &synErr) {
		url := synErr.File
		if url == "" {
			url = sourceURL
		}
		return Diagnostic{
			URL:     url,
			Line:    synErr.Line,
			Message: sanitizeDiagnosticMessage(synErr.Message),
		}
	}
	var scriptErr *ekuma.ScriptError
	if errors.As(err, &scriptErr) {
		return Diagnostic{
			URL:     sourceURL,
			Message: sanitizeDiagnosticMessage(scriptErr.Error()),
		}
	}
	return Diagnostic{
		URL:     sourceURL,
		Message: sanitizeDiagnosticMessage(err.Error()),
	}
}

func sanitizeDiagnosticMessage(msg string) string {
	// Keep diagnostic messages concise and single-line without leaking bodies.
	if idx := strings.IndexByte(msg, '\n'); idx >= 0 {
		msg = msg[:idx]
	}
	return truncateMessage(strings.TrimSpace(msg), defaultConsoleMaxLen)
}

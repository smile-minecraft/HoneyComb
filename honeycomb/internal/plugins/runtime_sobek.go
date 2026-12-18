package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/grafana/sobek"
)

// Entry point kinds a runtime resolves.
const (
	// InvocationCommand runs a palette command.
	InvocationCommand = "command"
	// InvocationEvent runs an event hook handler.
	InvocationEvent = "event"
	// InvocationSurface renders a declarative surface.
	InvocationSurface = "surface"
)

// Invocation is one plugin entry point call. Name carries the command id, the
// declared hook handler name, or the surface id depending on Kind.
type Invocation struct {
	// Kind is one of the Invocation constants.
	Kind string
	// Name is the entry point to resolve.
	Name string
	// Payload is the JSON request body, which may be empty.
	Payload json.RawMessage
}

// Runtime drives one loaded plugin. The embedded sobek sandbox and the
// out-of-process JSON-RPC host both implement it.
type Runtime interface {
	// Invoke runs one entry point and returns its JSON result. An entry point
	// that returns nothing yields a nil result and a nil error.
	Invoke(ctx context.Context, invocation Invocation) (json.RawMessage, error)
	// Close releases every resource the runtime holds.
	Close(ctx context.Context) error
}

// HostCall is a permission-checked request a plugin makes through host.call.
type HostCall struct {
	// PluginID is the plugin that issued the call.
	PluginID string
	// Class is one of the PermissionClass constants.
	Class string
	// Capability is the capability token or whitelisted network host.
	Capability string
	// Payload is the JSON argument the plugin passed, which may be empty.
	Payload json.RawMessage
}

// HostCallFunc services a host.call request after the firewall allowed it. The
// returned value is marshalled and handed back to the plugin.
type HostCallFunc func(ctx context.Context, call HostCall) (any, error)

// SandboxLimits bounds one embedded sobek invocation. Every field has a default
// that WithDefaults fills in, so a zero value is not a way to lift a limit.
//
// sobek does not expose native instruction-step counters or per-VM heap caps,
// so isolation relies on wall-clock Timeout (via Runtime.Interrupt),
// MaxCallStack, MaxHostCalls, MaxOutputBytes, MaxSourceBytes, and MaxLogEntries.
type SandboxLimits struct {
	// Timeout bounds the wall clock of a single invocation.
	Timeout time.Duration
	// MaxHostCalls bounds how many host calls one invocation may make.
	MaxHostCalls int
	// MaxOutputBytes bounds the JSON a single invocation may return.
	MaxOutputBytes int
	// MaxSourceBytes bounds the plugin entry script size.
	MaxSourceBytes int
	// MaxCallStack bounds the interpreter call stack depth.
	MaxCallStack int
	// MaxLogEntries bounds the retained host.log lines of one plugin.
	MaxLogEntries int
}

// DefaultSandboxLimits returns the limits the host applies unless overridden.
func DefaultSandboxLimits() SandboxLimits {
	return SandboxLimits{
		Timeout:        2 * time.Second,
		MaxHostCalls:   256,
		MaxOutputBytes: 256 << 10,
		MaxSourceBytes: 1 << 20,
		MaxCallStack:   128,
		MaxLogEntries:  128,
	}
}

// WithDefaults returns limits where every unset or negative field is replaced
// by its default, so a partially filled struct can never disable a bound.
func (l SandboxLimits) WithDefaults() SandboxLimits {
	defaults := DefaultSandboxLimits()
	if l.Timeout <= 0 {
		l.Timeout = defaults.Timeout
	}
	if l.MaxHostCalls <= 0 {
		l.MaxHostCalls = defaults.MaxHostCalls
	}
	if l.MaxOutputBytes <= 0 {
		l.MaxOutputBytes = defaults.MaxOutputBytes
	}
	if l.MaxSourceBytes <= 0 {
		l.MaxSourceBytes = defaults.MaxSourceBytes
	}
	if l.MaxCallStack <= 0 {
		l.MaxCallStack = defaults.MaxCallStack
	}
	if l.MaxLogEntries <= 0 {
		l.MaxLogEntries = defaults.MaxLogEntries
	}
	return l
}

// sobekHardeningScript removes every escape hatch from the freshly created
// global object before any plugin code runs: the eval and Function
// constructors, the module and process shims, and the prototype constructor
// links a script could use to recover the Function constructor.
const sobekHardeningScript = "(function () {" +
	"  \"use strict\";" +
	"  var g = globalThis;" +
	"  var ctors = [Object, Function, Array, String, Number, Boolean, RegExp, Date," +
	"    Error, Map, Set, Promise];" +
	"  var removed = [\"eval\", \"Function\", \"Proxy\", \"Reflect\", \"WebAssembly\", \"require\"," +
	"    \"process\", \"module\", \"exports\", \"fetch\", \"XMLHttpRequest\", \"setTimeout\"," +
	"    \"setInterval\", \"setImmediate\", \"clearTimeout\", \"clearInterval\", \"console\"];" +
	"  for (var i = 0; i < removed.length; i++) {" +
	"    try { delete g[removed[i]]; } catch (e) {}" +
	"    try { g[removed[i]] = undefined; } catch (e) {}" +
	"  }" +
	"  var cut = function () {" +
	"    for (var i = 0; i < arguments.length; i++) {" +
	"      var prototype = arguments[i];" +
	"      if (!prototype) { continue; }" +
	"      try {" +
	"        Object.defineProperty(prototype, \"constructor\", {" +
	"          value: undefined, writable: false, configurable: false, enumerable: false" +
	"        });" +
	"      } catch (e) {}" +
	"      try { Object.freeze(prototype); } catch (e) {}" +
	"    }" +
	"  };" +
	"  for (var j = 0; j < ctors.length; j++) {" +
	"    try { if (ctors[j] && ctors[j].prototype) { cut(ctors[j].prototype); } } catch (e) {}" +
	"  }" +
	"  try { cut(Object.getPrototypeOf(async function () {})); } catch (e) {}" +
	"  try { cut(Object.getPrototypeOf(function* () {})); } catch (e) {}" +
	"  return true;" +
	"})()"

// sobekWrapperTemplate wraps a plugin entry script so that every dangerous name
// is lexically shadowed by an undefined parameter and the script cannot reach a
// global this. The host passes only host and register; the wrapper returns the
// entry points the script declared at its top level.
const sobekWrapperTemplate = "(function (host, register, Function, Proxy, Reflect, globalThis, self, window," +
	"  document, require, process, module, exports, console, fetch, XMLHttpRequest," +
	"  WebAssembly, setTimeout, setInterval, clearTimeout, clearInterval) {" +
	"  \"use strict\";" +
	"  var plugin;" +
	"  var onCommand;" +
	"  var onRender;" +
	"%s" +
	"  return { plugin: plugin, onCommand: onCommand, onRender: onRender };" +
	"})"

// interruptGuard records why an invocation was interrupted. The first reason
// wins so a timeout is never overwritten by a later cancellation.
type interruptGuard struct {
	mu     sync.Mutex
	vm     *sobek.Runtime
	reason error
	fired  bool
}

// fire interrupts the interpreter with err unless it was already interrupted.
func (g *interruptGuard) fire(err error) {
	g.mu.Lock()
	if g.fired {
		g.mu.Unlock()
		return
	}
	g.fired = true
	g.reason = err
	g.mu.Unlock()
	g.vm.Interrupt(err)
}

// cause returns the recorded interrupt reason, or nil.
func (g *interruptGuard) cause() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reason
}

// hostError records the Go error behind a host bridge failure so that the
// invocation error keeps its identity for errors.Is.
type hostError struct {
	mu  sync.Mutex
	err error
}

// set remembers the first host bridge failure.
func (h *hostError) set(err error) {
	h.mu.Lock()
	if h.err == nil {
		h.err = err
	}
	h.mu.Unlock()
}

// get returns the recorded failure, or nil.
func (h *hostError) get() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.err
}

// handlerTable collects the handler object a plugin publishes through register.
type handlerTable struct {
	mu     sync.Mutex
	object *sobek.Object
}

// set stores the handler object.
func (t *handlerTable) set(object *sobek.Object) {
	t.mu.Lock()
	t.object = object
	t.mu.Unlock()
}

// get returns the handler object, which may be nil.
func (t *handlerTable) get() *sobek.Object {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.object
}

// sobekRuntime runs one plugin inside a fresh sobek virtual machine per
// invocation. A new VM means no state leaks between calls, every call starts
// from the hardened global object, and a runaway script can always be
// interrupted and discarded.
type sobekRuntime struct {
	pluginID string
	dir      string
	entry    string
	source   []byte
	limits   SandboxLimits
	firewall *Firewall
	auditor  *Auditor
	hostCall HostCallFunc

	mu     sync.Mutex
	logs   []string
	closed bool
}

// newSobekRuntime reads and bounds the plugin entry script. It only accepts a
// regular file that already passed containment checks.
func newSobekRuntime(pluginID, dir, entry string, limits SandboxLimits, firewall *Firewall, auditor *Auditor, hostCall HostCallFunc) (*sobekRuntime, error) {
	limits = limits.WithDefaults()
	info, err := os.Lstat(entry)
	if err != nil {
		return nil, fmt.Errorf("plugins: inspecting %s entry: %w", pluginID, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s entry is not a regular file", ErrUnsafePath, pluginID)
	}
	if info.Size() > int64(limits.MaxSourceBytes) {
		return nil, fmt.Errorf("%w: %s entry is larger than %d bytes", ErrSandboxBudget, pluginID, limits.MaxSourceBytes)
	}
	source, err := os.ReadFile(entry)
	if err != nil {
		return nil, fmt.Errorf("plugins: reading %s entry: %w", pluginID, err)
	}
	return &sobekRuntime{
		pluginID: pluginID,
		dir:      dir,
		entry:    entry,
		source:   source,
		limits:   limits,
		firewall: firewall,
		auditor:  auditor,
		hostCall: hostCall,
	}, nil
}

// Logs returns a copy of the bounded host.log lines the plugin produced.
func (r *sobekRuntime) Logs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.logs...)
}

// Close discards the plugin source and stops every later invocation.
func (r *sobekRuntime) Close(_ context.Context) error {
	r.mu.Lock()
	r.closed = true
	r.logs = nil
	r.mu.Unlock()
	return nil
}

// appendLog records one host.log line within the configured bound.
func (r *sobekRuntime) appendLog(line string) {
	if len(line) > 1024 {
		line = line[:1024]
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.logs) >= r.limits.MaxLogEntries {
		return
	}
	r.logs = append(r.logs, line)
}

// Invoke runs one entry point in a freshly built, hardened virtual machine.
func (r *sobekRuntime) Invoke(ctx context.Context, invocation Invocation) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return nil, fmt.Errorf("%w: plugin %s is closed", ErrRuntimeUnavailable, r.pluginID)
	}

	vm := sobek.New()
	vm.SetMaxCallStackSize(r.limits.MaxCallStack)

	guard := &interruptGuard{vm: vm}
	finished := make(chan struct{})
	go func() {
		timer := time.NewTimer(r.limits.Timeout)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			guard.fire(fmt.Errorf("%w: %s: %v", ErrSandboxTimeout, r.pluginID, ctx.Err()))
		case <-timer.C:
			guard.fire(fmt.Errorf("%w: %s exceeded %s", ErrSandboxTimeout, r.pluginID, r.limits.Timeout))
		case <-finished:
		}
	}()
	defer close(finished)

	if _, err := vm.RunString(sobekHardeningScript); err != nil {
		return nil, fmt.Errorf("plugins: hardening the sandbox for %s: %w", r.pluginID, err)
	}
	program, err := sobek.Compile(r.entry, fmt.Sprintf(sobekWrapperTemplate, r.source), true)
	if err != nil {
		return nil, fmt.Errorf("plugins: compiling %s entry: %w", r.pluginID, err)
	}
	evaluated, err := vm.RunProgram(program)
	if err != nil {
		return nil, r.classify(ctx, err, guard, nil)
	}
	factory, ok := sobek.AssertFunction(evaluated)
	if !ok {
		return nil, fmt.Errorf("plugins: %s entry did not evaluate to an entry function", r.pluginID)
	}

	handlers := &handlerTable{}
	bridge := &sandboxBridge{
		runtime: r,
		vm:      vm,
		ctx:     ctx,
		guard:   guard,
		errors:  &hostError{},
	}
	registerFn := func(call sobek.FunctionCall) sobek.Value {
		if len(call.Arguments) == 0 {
			return sobek.Undefined()
		}
		value := call.Argument(0)
		if value == nil || sobek.IsUndefined(value) || sobek.IsNull(value) {
			return sobek.Undefined()
		}
		handlers.set(value.ToObject(vm))
		return sobek.Undefined()
	}
	declared, err := factory(sobek.Undefined(), bridge.hostObject(), vm.ToValue(registerFn))
	if err != nil {
		return nil, r.classify(ctx, err, guard, bridge.errors)
	}
	if hostErr := bridge.errors.get(); hostErr != nil {
		return nil, hostErr
	}

	objects := make([]*sobek.Object, 0, 3)
	if registered := handlers.get(); registered != nil {
		objects = append(objects, registered)
	}
	if declared != nil && !sobek.IsUndefined(declared) && !sobek.IsNull(declared) {
		declaredObject := declared.ToObject(vm)
		if declaredObject != nil {
			objects = append(objects, declaredObject)
			if nested := declaredObject.Get("plugin"); nested != nil && !sobek.IsUndefined(nested) && !sobek.IsNull(nested) {
				if nestedObject := nested.ToObject(vm); nestedObject != nil {
					objects = append(objects, nestedObject)
				}
			}
		}
	}

	names, args, err := r.resolveInvocation(vm, invocation)
	if err != nil {
		return nil, err
	}
	callable, found := resolveHandler(objects, names...)
	if !found {
		return nil, fmt.Errorf("%w: %s does not export %s", ErrHandlerNotFound, r.pluginID, strings.Join(names, " or "))
	}
	out, err := callable(sobek.Undefined(), args...)
	if err != nil {
		return nil, r.classify(ctx, err, guard, bridge.errors)
	}
	if hostErr := bridge.errors.get(); hostErr != nil {
		return nil, hostErr
	}
	if out == nil || sobek.IsUndefined(out) || sobek.IsNull(out) {
		return nil, nil
	}
	encoded, err := json.Marshal(out.Export())
	if err != nil {
		return nil, fmt.Errorf("plugins: %s returned a result that is not JSON serialisable: %w", r.pluginID, err)
	}
	if len(encoded) > r.limits.MaxOutputBytes {
		return nil, fmt.Errorf("%w: %s result is larger than %d bytes", ErrSandboxBudget, r.pluginID, r.limits.MaxOutputBytes)
	}
	return encoded, nil
}

// resolveInvocation turns an invocation into the handler names to try and the
// arguments to call them with.
func (r *sobekRuntime) resolveInvocation(vm *sobek.Runtime, invocation Invocation) ([]string, []sobek.Value, error) {
	payload := sobek.Undefined()
	if len(invocation.Payload) > 0 {
		var decoded any
		if err := json.Unmarshal(invocation.Payload, &decoded); err != nil {
			return nil, nil, fmt.Errorf("plugins: %s payload is not valid JSON: %w", r.pluginID, err)
		}
		payload = vm.ToValue(decoded)
	}
	switch invocation.Kind {
	case InvocationCommand:
		return []string{"onCommand", "command"}, []sobek.Value{vm.ToValue(invocation.Name), payload}, nil
	case InvocationSurface:
		return []string{"onRender", "render"}, []sobek.Value{vm.ToValue(invocation.Name), payload}, nil
	case InvocationEvent:
		name := strings.TrimSpace(invocation.Name)
		if name == "" {
			return nil, nil, fmt.Errorf("%w: event hook without a handler name", ErrHandlerNotFound)
		}
		return []string{name, "onEvent"}, []sobek.Value{payload}, nil
	default:
		return nil, nil, fmt.Errorf("%w: unknown invocation kind %q", ErrHandlerNotFound, invocation.Kind)
	}
}

// classify turns a VM error into a host error, preserving the reason an
// invocation was interrupted and the identity of a refused host call.
func (r *sobekRuntime) classify(ctx context.Context, err error, guard *interruptGuard, recorded *hostError) error {
	if recorded != nil {
		if hostErr := recorded.get(); hostErr != nil {
			return hostErr
		}
	}
	if cause := guard.cause(); cause != nil {
		if r.auditor != nil {
			_ = r.auditor.Emit(ctx, EventPluginRuntimeTimeout, map[string]string{
				"pluginId": r.pluginID,
				"reason":   cause.Error(),
			})
		}
		return cause
	}
	var interrupted *sobek.InterruptedError
	if errors.As(err, &interrupted) {
		return fmt.Errorf("%w: %s was interrupted", ErrSandboxTimeout, r.pluginID)
	}
	var overflow *sobek.StackOverflowError
	if errors.As(err, &overflow) {
		return fmt.Errorf("%w: %s exceeded the call stack limit", ErrSandboxBudget, r.pluginID)
	}
	return fmt.Errorf("plugins: %s failed: %w", r.pluginID, err)
}

// resolveHandler returns the first callable named after one of names across the
// handler objects a plugin published.
func resolveHandler(objects []*sobek.Object, names ...string) (sobek.Callable, bool) {
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			continue
		}
		for _, object := range objects {
			if object == nil {
				continue
			}
			value := object.Get(name)
			if value == nil || sobek.IsUndefined(value) || sobek.IsNull(value) {
				continue
			}
			if callable, ok := sobek.AssertFunction(value); ok {
				return callable, true
			}
		}
	}
	return nil, false
}

// sandboxBridge is the only surface a sobek plugin can reach the host through.
// Every call is budgeted, permission checked, and bounded in size.
type sandboxBridge struct {
	runtime *sobekRuntime
	vm      *sobek.Runtime
	ctx     context.Context
	guard   *interruptGuard
	errors  *hostError
	object  *sobek.Object
	calls   int
}

// hostObject returns the host bridge object handed to the plugin, building it
// on first use.
func (b *sandboxBridge) hostObject() *sobek.Object {
	if b.object != nil {
		return b.object
	}
	object := b.vm.NewObject()
	_ = object.Set("pluginId", b.runtime.pluginID)
	_ = object.Set("log", func(call sobek.FunctionCall) sobek.Value {
		line := ""
		if len(call.Arguments) > 0 {
			line = call.Argument(0).String()
		}
		b.runtime.appendLog(line)
		return sobek.Undefined()
	})
	_ = object.Set("call", func(call sobek.FunctionCall) sobek.Value {
		return b.call(call)
	})
	b.object = object
	return b.object
}

// call implements host.call(class, capability, payload). A refused capability or
// a host failure aborts the running script instead of returning a value the
// plugin could mistake for success.
func (b *sandboxBridge) call(call sobek.FunctionCall) sobek.Value {
	b.calls++
	if b.calls > b.runtime.limits.MaxHostCalls {
		b.guard.fire(fmt.Errorf("%w: %s exceeded %d host calls",
			ErrSandboxBudget, b.runtime.pluginID, b.runtime.limits.MaxHostCalls))
		return sobek.Undefined()
	}
	class := strings.TrimSpace(call.Argument(0).String())
	capability := strings.TrimSpace(call.Argument(1).String())
	payload := json.RawMessage(nil)
	if len(call.Arguments) > 2 {
		argument := call.Argument(2)
		if argument != nil && !sobek.IsUndefined(argument) && !sobek.IsNull(argument) {
			encoded, err := json.Marshal(argument.Export())
			if err != nil {
				b.fail(fmt.Errorf("plugins: %s host.call payload is not JSON serialisable: %w", b.runtime.pluginID, err))
				return sobek.Undefined()
			}
			payload = encoded
		}
	}
	if b.runtime.firewall != nil {
		if err := b.runtime.firewall.Check(b.ctx, b.runtime.pluginID, class, capability); err != nil {
			b.fail(err)
			return sobek.Undefined()
		}
	}
	if b.runtime.hostCall == nil {
		b.fail(fmt.Errorf("%w: %s/%s is not serviced by the host", ErrPermissionDenied, class, capability))
		return sobek.Undefined()
	}
	result, err := b.runtime.hostCall(b.ctx, HostCall{
		PluginID:   b.runtime.pluginID,
		Class:      class,
		Capability: capability,
		Payload:    payload,
	})
	if err != nil {
		b.fail(err)
		return sobek.Undefined()
	}
	value, err := b.value(result)
	if err != nil {
		b.fail(err)
		return sobek.Undefined()
	}
	return value
}

// value converts a host result into a sobek value through JSON so the plugin
// only ever sees plain data.
func (b *sandboxBridge) value(result any) (sobek.Value, error) {
	if result == nil {
		return sobek.Null(), nil
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("plugins: encoding host result: %w", err)
	}
	if len(encoded) > b.runtime.limits.MaxOutputBytes {
		return nil, fmt.Errorf("%w: host result is larger than %d bytes",
			ErrSandboxBudget, b.runtime.limits.MaxOutputBytes)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return nil, fmt.Errorf("plugins: decoding host result: %w", err)
	}
	return b.vm.ToValue(decoded), nil
}

// fail records a bridge failure and interrupts the running VM so a plugin
// cannot continue past or catch a refused capability.
func (b *sandboxBridge) fail(err error) {
	b.errors.set(err)
	b.guard.fire(err)
}

package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/grafana/sobek"
)

const (
	// scriptName labels the top level source in JavaScript stack traces.
	scriptName = "codemode.js"
	// preludeName labels the sandbox bootstrap script.
	preludeName = "codemode-sandbox.js"
	// interruptTimeout is the payload handed to Runtime.Interrupt when the run
	// deadline expires.
	interruptTimeout = "timeout"
)

// sandboxPrelude closes every dynamic code generation entry point (the eval
// and Function globals plus the constructor property of the function
// prototypes) and freezes the injected host objects. Scripts keep the ES6+
// standard library; they just cannot synthesise new source text or replace
// tools or console.
const sandboxPrelude = `(function () {
	"use strict";
	var deny = function deny() {
		throw new TypeError("dynamic code generation is disabled in the CodeMode sandbox");
	};
	var locked = { value: deny, writable: false, enumerable: false, configurable: false };
	Object.defineProperty(globalThis, "eval", locked);
	Object.defineProperty(globalThis, "Function", locked);
	// sobek exposes a Function.prototype object that is not the prototype of
	// function instances, so both views have to be locked down.
	var prototypes = [
		Object.getPrototypeOf(function () {}),
		Function.prototype,
		Object.getPrototypeOf(function* () {}),
		Object.getPrototypeOf(async function () {})
	];
	for (var i = 0; i < prototypes.length; i++) {
		Object.defineProperty(prototypes[i], "constructor", locked);
	}
	Object.freeze(tools);
	Object.freeze(console);
})();`

// runner holds the state of a single Run. It is only touched by the goroutine
// executing the script; the watchdog goroutine only calls Runtime.Interrupt,
// which sobek guards internally.
type runner struct {
	host Host
	cfg  Config
	ctx  context.Context
	sink *outputSink
	vm   *sobek.Runtime

	// stringify renders console arguments; nil falls back to Value.String.
	stringify sobek.Callable

	searchCalls int
	execCalls   int
	hostCalls   int
	// limitHit records that the host call budget was exhausted, which also
	// holds when the script swallowed the related exception.
	limitHit bool

	// valueSpillPath is set when an oversized completion value was spilled.
	valueSpillPath string
}

// newRunner builds the per run state for a fresh runtime.
func newRunner(host Host, cfg Config, ctx context.Context) *runner {
	return &runner{
		host: host,
		cfg:  cfg,
		ctx:  ctx,
		sink: newOutputSink(cfg.MaxOutputBytes, cfg.SpillDir),
	}
}

// install wires the only host capabilities into a fresh runtime and locks the
// sandbox down.
func (r *runner) install(vm *sobek.Runtime) error {
	r.vm = vm

	tools := vm.NewObject()
	if err := tools.Set("search", r.search); err != nil {
		return fmt.Errorf("codemode: expose tools.search: %w", err)
	}
	if err := tools.Set("exec", r.exec); err != nil {
		return fmt.Errorf("codemode: expose tools.exec: %w", err)
	}
	if err := vm.Set("tools", tools); err != nil {
		return fmt.Errorf("codemode: expose tools: %w", err)
	}

	console := vm.NewObject()
	for _, name := range []string{"log", "info", "debug", "warn", "error"} {
		if err := console.Set(name, r.consoleLog); err != nil {
			return fmt.Errorf("codemode: expose console.%s: %w", name, err)
		}
	}
	if err := vm.Set("console", console); err != nil {
		return fmt.Errorf("codemode: expose console: %w", err)
	}

	if stringify, err := lookupStringify(vm); err == nil {
		r.stringify = stringify
	}

	if _, err := vm.RunScript(preludeName, sandboxPrelude); err != nil {
		return fmt.Errorf("codemode: install sandbox prelude: %w", err)
	}
	return nil
}

// lookupStringify resolves JSON.stringify so console arguments are rendered the
// way JSON sees them.
func lookupStringify(vm *sobek.Runtime) (sobek.Callable, error) {
	jsonValue := vm.Get("JSON")
	if jsonValue == nil || sobek.IsUndefined(jsonValue) || sobek.IsNull(jsonValue) {
		return nil, errors.New("codemode: JSON global is missing")
	}
	fn := jsonValue.ToObject(vm).Get("stringify")
	if fn == nil || sobek.IsUndefined(fn) || sobek.IsNull(fn) {
		return nil, errors.New("codemode: JSON.stringify is missing")
	}
	stringify, ok := sobek.AssertFunction(fn)
	if !ok {
		return nil, errors.New("codemode: JSON.stringify is not callable")
	}
	return stringify, nil
}

// search implements tools.search(query).
func (r *runner) search(query string) (any, error) {
	if err := r.reserveHostCall(); err != nil {
		return nil, err
	}
	r.searchCalls++
	return r.host.Search(r.ctx, query)
}

// exec implements tools.exec(name, args).
func (r *runner) exec(name string, args any) (any, error) {
	if err := r.reserveHostCall(); err != nil {
		return nil, err
	}
	r.execCalls++
	return r.host.Exec(r.ctx, name, args)
}

// reserveHostCall enforces the run context and the host call budget before a
// host callback is allowed to run. Exhausting the budget interrupts the
// runtime so a script cannot swallow the failure and keep looping.
func (r *runner) reserveHostCall() error {
	if err := r.ctx.Err(); err != nil {
		return fmt.Errorf("codemode: run context finished: %w", err)
	}
	if r.hostCalls >= r.cfg.MaxHostCalls {
		r.limitHit = true
		r.vm.Interrupt(ErrHostCallLimit)
		return fmt.Errorf("%w: script requested more than %d host calls", ErrHostCallLimit, r.cfg.MaxHostCalls)
	}
	r.hostCalls++
	return nil
}

// consoleLog captures one console call as a single log line.
func (r *runner) consoleLog(call sobek.FunctionCall) sobek.Value {
	parts := make([]string, 0, len(call.Arguments))
	for _, arg := range call.Arguments {
		parts = append(parts, r.formatValue(arg))
	}
	r.sink.AddLine(strings.Join(parts, " "))
	return sobek.Undefined()
}

// formatValue renders one console argument the way a JSON aware console does.
func (r *runner) formatValue(value sobek.Value) string {
	switch {
	case value == nil || sobek.IsUndefined(value):
		return "undefined"
	case sobek.IsNull(value):
		return "null"
	}
	if _, isFunction := sobek.AssertFunction(value); isFunction {
		return "[Function]"
	}
	if _, isObject := value.(*sobek.Object); isObject && r.stringify != nil {
		if rendered, err := r.stringify(sobek.Undefined(), value); err == nil && rendered != nil && !sobek.IsUndefined(rendered) {
			return rendered.String()
		}
	}
	return value.String()
}

// finish turns the runtime state into a Result. The returned Result is never
// nil so that callers keep counters and logs of a failed run.
func (r *runner) finish(value sobek.Value, runErr error, parent context.Context, start time.Time) (*Result, error) {
	res := &Result{
		Logs:             r.sink.Summary(),
		SearchCalls:      r.searchCalls,
		ExecCalls:        r.execCalls,
		HostCalls:        r.hostCalls,
		Truncated:        r.sink.Truncated(),
		SpillPath:        r.sink.SpillPath(),
		OutputSpillCount: r.sink.SpillCount(),
	}

	err := r.classify(runErr, parent)
	if err == nil {
		res.Value = exportValue(value)
		if spillErr := r.boundValue(res); spillErr != nil {
			err = spillErr
		}
	}
	if r.valueSpillPath != "" {
		res.Truncated = true
		res.OutputSpillCount++
		if res.SpillPath == "" {
			res.SpillPath = r.valueSpillPath
		}
	}
	if closeErr := r.sink.Close(); closeErr != nil && err == nil {
		err = fmt.Errorf("codemode: capture output: %w", closeErr)
	}
	res.Duration = time.Since(start)
	return res, err
}

// classify maps the runtime outcome onto the package error vocabulary.
func (r *runner) classify(runErr error, parent context.Context) error {
	var interrupted *sobek.InterruptedError
	switch {
	case errors.Is(runErr, ErrHostCallLimit), runErr == nil && r.limitHit:
		return fmt.Errorf("%w: script requested more than %d host calls", ErrHostCallLimit, r.cfg.MaxHostCalls)
	case errors.As(runErr, &interrupted):
		if err := parent.Err(); err != nil {
			return err
		}
		return ErrTimeout
	case runErr != nil:
		return newScriptError(runErr)
	default:
		return nil
	}
}

// newScriptError renders a runtime failure as a ScriptError.
func newScriptError(err error) *ScriptError {
	message := err.Error()
	var exception *sobek.Exception
	if errors.As(err, &exception) {
		if value := exception.Value(); value != nil && !sobek.IsUndefined(value) && !sobek.IsNull(value) {
			message = value.String()
		}
	}
	return &ScriptError{Message: message, Cause: err}
}

// exportValue converts the completion value of the script into a Go value.
func exportValue(value sobek.Value) any {
	if value == nil || sobek.IsUndefined(value) || sobek.IsNull(value) {
		return nil
	}
	return value.Export()
}

// boundValue spills an oversized completion value and replaces it with a
// head/tail summary so a script cannot return unbounded data.
func (r *runner) boundValue(res *Result) error {
	if res.Value == nil {
		return nil
	}
	payload, err := json.Marshal(res.Value)
	if err != nil || len(payload) <= r.cfg.MaxOutputBytes {
		return nil
	}
	path, err := writeSpillFile(r.cfg.SpillDir, ".json", payload)
	if err != nil {
		return fmt.Errorf("codemode: spill oversized value: %w", err)
	}
	text := string(payload)
	headSize := r.cfg.MaxOutputBytes / 2
	res.Value = map[string]any{
		"truncated": true,
		"bytes":     len(payload),
		"spillPath": path,
		"head":      clipBytesFromHead(text, headSize),
		"tail":      clipBytesFromTail(text, r.cfg.MaxOutputBytes-headSize),
	}
	r.valueSpillPath = path
	return nil
}

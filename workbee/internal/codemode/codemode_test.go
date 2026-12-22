package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNewValidation(t *testing.T) {
	t.Parallel()
	if _, err := New(nil, Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("New(nil, Config{}) error = %v, want ErrInvalidConfig", err)
	}

	exec := newExecutor(t, &fakeHost{}, Config{})
	if _, err := exec.Run(nil, "1 + 1"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Run(nil, script) error = %v, want ErrInvalidConfig", err)
	}
	for _, script := range []string{"", "   ", "\n\t\n"} {
		res, err := exec.Run(context.Background(), script)
		if !errors.Is(err, ErrEmptyScript) {
			t.Fatalf("Run(%q) error = %v, want ErrEmptyScript", script, err)
		}
		if res != nil {
			t.Fatalf("Run(%q) result = %#v, want nil", script, res)
		}
	}
}

func TestConfigDefaults(t *testing.T) {
	t.Parallel()
	exec := newExecutor(t, &fakeHost{}, Config{})
	cfg := exec.Config()
	if cfg.Timeout != DefaultTimeout {
		t.Fatalf("Timeout = %v, want %v", cfg.Timeout, DefaultTimeout)
	}
	if cfg.MaxOutputBytes != DefaultMaxOutputBytes {
		t.Fatalf("MaxOutputBytes = %d, want %d", cfg.MaxOutputBytes, DefaultMaxOutputBytes)
	}
	if cfg.MaxHostCalls != DefaultMaxHostCalls {
		t.Fatalf("MaxHostCalls = %d, want %d", cfg.MaxHostCalls, DefaultMaxHostCalls)
	}
	if want := filepath.Join(os.TempDir(), defaultSpillDirName); cfg.SpillDir != want {
		t.Fatalf("SpillDir = %q, want %q", cfg.SpillDir, want)
	}

	custom := Config{Timeout: 2 * time.Second, MaxOutputBytes: 128, MaxHostCalls: 3, SpillDir: t.TempDir()}
	exec = newExecutor(t, &fakeHost{}, custom)
	if got := exec.Config(); got != custom {
		t.Fatalf("Config() = %+v, want %+v", got, custom)
	}
}

func TestRunBatchHostCalls(t *testing.T) {
	t.Parallel()
	host := &fakeHost{}
	exec := newExecutor(t, host, Config{Timeout: 5 * time.Second})

	script := `
const search = tools.search("honeycomb sobek");
const first = tools.exec("grep", { pattern: "sobek", path: "go.mod" });
const second = tools.exec("read", { path: "README.md" });
console.log("searched", search.total);
console.log("grep", first.args.pattern, second.name);
({ queries: [search.query, second.name], total: search.total, pattern: first.args.pattern });
`
	res := mustRun(t, exec, script)

	if res.SearchCalls != 1 || res.ExecCalls != 2 || res.HostCalls != 3 {
		t.Fatalf("counters = search %d exec %d host %d, want 1/2/3", res.SearchCalls, res.ExecCalls, res.HostCalls)
	}
	if res.Truncated || res.SpillPath != "" || res.OutputSpillCount != 0 {
		t.Fatalf("unexpected spill state: truncated=%v path=%q count=%d", res.Truncated, res.SpillPath, res.OutputSpillCount)
	}
	// Windows advances its monotonic clock on clock interrupts, so work
	// shorter than one tick legitimately measures as 0 there.
	if runtime.GOOS != "windows" && res.Duration <= 0 {
		t.Fatalf("Duration = %v, want > 0", res.Duration)
	}

	wantLogs := []string{"searched 15", "grep sobek read"}
	if len(res.Logs) != len(wantLogs) {
		t.Fatalf("Logs = %#v, want %#v", res.Logs, wantLogs)
	}
	for i, want := range wantLogs {
		if res.Logs[i] != want {
			t.Fatalf("Logs[%d] = %q, want %q", i, res.Logs[i], want)
		}
	}

	value := jsonObject(t, res.Value)
	queries := jsonArray(t, value["queries"])
	if len(queries) != 2 || queries[0] != "honeycomb sobek" || queries[1] != "read" {
		t.Fatalf("queries = %#v, want [honeycomb sobek read]", queries)
	}
	if value["total"] != float64(15) || value["pattern"] != "sobek" {
		t.Fatalf("value = %#v, want total 15 and pattern sobek", value)
	}

	searches := host.recordedSearches()
	if len(searches) != 1 || searches[0] != "honeycomb sobek" {
		t.Fatalf("recorded searches = %#v", searches)
	}
	execs := host.recordedExecs()
	if len(execs) != 2 || execs[0].Name != "grep" || execs[1].Name != "read" {
		t.Fatalf("recorded execs = %#v", execs)
	}
	grepArgs, ok := execs[0].Args.(map[string]any)
	if !ok || grepArgs["pattern"] != "sobek" || grepArgs["path"] != "go.mod" {
		t.Fatalf("grep args = %#v, want pattern=sobek path=go.mod", execs[0].Args)
	}
	for i, hasDeadline := range host.recordedDeadlines() {
		if !hasDeadline {
			t.Fatalf("host callback %d received an unbounded context", i)
		}
	}
}

func TestRunIsStateless(t *testing.T) {
	t.Parallel()
	host := &fakeHost{}
	exec := newExecutor(t, host, Config{Timeout: 5 * time.Second})

	first := mustRun(t, exec, "globalThis.leaked = \"secret\"; var counter = 7; tools.search(\"one\"); counter")
	if got := jsonValue(t, first.Value); got != float64(7) {
		t.Fatalf("first value = %#v, want 7", got)
	}
	if first.SearchCalls != 1 {
		t.Fatalf("first SearchCalls = %d, want 1", first.SearchCalls)
	}

	second := mustRun(t, exec, "[typeof leaked, typeof counter, typeof tools.exec]")
	state := jsonArray(t, second.Value)
	want := []string{"undefined", "undefined", "function"}
	for i, wantValue := range want {
		if state[i] != wantValue {
			t.Fatalf("state[%d] = %#v, want %q", i, state[i], wantValue)
		}
	}
	if second.SearchCalls != 0 || second.ExecCalls != 0 || second.HostCalls != 0 {
		t.Fatalf("second counters = %d/%d/%d, want 0/0/0", second.SearchCalls, second.ExecCalls, second.HostCalls)
	}
	searches := host.recordedSearches()
	if len(searches) != 1 || searches[0] != "one" {
		t.Fatalf("recorded searches = %#v, want [one]", searches)
	}
}

func TestRunHostGlobalsAreAbsent(t *testing.T) {
	t.Parallel()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second})

	names := []string{
		"require", "module", "exports", "__dirname", "__filename", "process", "fs", "net",
		"http", "https", "fetch", "XMLHttpRequest", "WebSocket", "Buffer", "setTimeout",
		"setInterval", "setImmediate", "clearTimeout", "clearInterval", "clearImmediate",
		"Worker", "Deno", "Bun", "readFile", "readFileSync", "WebAssembly", "Atomics",
		"SharedArrayBuffer", "structuredClone", "queueMicrotask", "TextEncoder", "URL",
	}
	script := "const names = " + mustJSON(t, names) + `;
const found = names.filter((name) => typeof globalThis[name] !== "undefined");
found;
`
	found := jsonArray(t, mustRun(t, exec, script).Value)
	if len(found) != 0 {
		t.Fatalf("sandbox exposes host globals: %#v", found)
	}

	forbidden := []struct {
		name    string
		script  string
		message string
	}{
		{"require fs", `require("fs").readFileSync("/etc/passwd", "utf8")`, "not defined"},
		{"require net", `require("net").connect(80, "example.com")`, "not defined"},
		{"fs read", `fs.readFileSync("/etc/passwd", "utf8")`, "not defined"},
		{"process env", `process.env.PATH`, "not defined"},
		{"process exit", `process.exit(1)`, "not defined"},
		{"net connect", `net.connect(80, "example.com")`, "not defined"},
		{"http get", `http.get("http://example.com")`, "not defined"},
		{"fetch", `fetch("http://example.com")`, "not defined"},
		{"xhr", `new XMLHttpRequest()`, "not defined"},
		{"buffer", `Buffer.from("secret")`, "not defined"},
		{"module require", `module.require("fs")`, "not defined"},
		{"timer", `setTimeout("1", 1)`, "not defined"},
		{"global process", `globalThis.process.version`, "of undefined"},
		{"computed fetch", `globalThis["fe" + "tch"]("http://example.com")`, "no member 'fetch'"},
	}
	for _, forbidden := range forbidden {
		t.Run(forbidden.name, func(t *testing.T) {
			res, err := exec.Run(context.Background(), forbidden.script)
			scriptErr := scriptError(t, err)
			if !strings.Contains(scriptErr.Message, forbidden.message) {
				t.Fatalf("message = %q, want it to contain %q", scriptErr.Message, forbidden.message)
			}
			if res == nil {
				t.Fatal("Run returned a nil Result for a script error")
			}
			if res.Value != nil {
				t.Fatalf("Value = %#v, want nil for a failed run", res.Value)
			}
			if res.HostCalls != 0 {
				t.Fatalf("HostCalls = %d, want 0", res.HostCalls)
			}
		})
	}
}

func TestRunDynamicImportIsRejected(t *testing.T) {
	t.Parallel()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second})

	res := mustRun(t, exec, `
import("node:fs").then(
	() => console.log("imported"),
	(err) => console.log("import rejected", String(err))
);
"started";
`)
	if got := jsonValue(t, res.Value); got != "started" {
		t.Fatalf("Value = %#v, want started", got)
	}
	if len(res.Logs) != 1 {
		t.Fatalf("Logs = %#v, want a single rejection line", res.Logs)
	}
	if !strings.HasPrefix(res.Logs[0], "import rejected") || !strings.Contains(res.Logs[0], "dynamic modules not enabled") {
		t.Fatalf("Logs[0] = %q, want the dynamic import rejection", res.Logs[0])
	}
}

func TestRunAsyncJobsDrain(t *testing.T) {
	t.Parallel()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second})

	res := mustRun(t, exec, `
(async () => {
	const value = await Promise.resolve(21);
	console.log("awaited", value * 2);
})();
"started";
`)
	if got := jsonValue(t, res.Value); got != "started" {
		t.Fatalf("Value = %#v, want started", got)
	}
	if len(res.Logs) != 1 || res.Logs[0] != "awaited 42" {
		t.Fatalf("Logs = %#v, want [awaited 42]", res.Logs)
	}
	if res.SearchCalls != 0 || res.HostCalls != 0 {
		t.Fatalf("counters = %d/%d, want zero", res.SearchCalls, res.HostCalls)
	}
}

func TestRunBlocksDynamicCodeGeneration(t *testing.T) {
	t.Parallel()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second})

	cases := map[string]string{
		"eval":              `eval("1 + 1")`,
		"eval indirect":     `(0, eval)("1 + 1")`,
		"eval global":       `globalThis.eval("1 + 1")`,
		"eval computed":     `globalThis["ev" + "al"]("1 + 1")`,
		"Function global":   `Function("return 1")()`,
		"Function new":      `new Function("return 1")()`,
		"function chain":    `(function () {}).constructor("return 1")()`,
		"arrow chain":       `(() => {}).constructor("return 1")()`,
		"class chain":       `(class {}).constructor("return 1")()`,
		"native chain":      `Array.constructor("return 1")()`,
		"bound chain":       `(function () {}).bind(null).constructor("return 1")()`,
		"generator chain":   `(function* () {}).constructor("yield 1")`,
		"async chain":       `(async function () {}).constructor("return 1")`,
		"async arrow chain": `(async () => {}).constructor("return 1")`,
		"proto constructor": `Object.getPrototypeOf(function () {}).constructor("return 1")`,
		"obj constructor":   `({}).constructor.constructor("return 1")()`,
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			res, err := exec.Run(context.Background(), script)
			scriptErr := scriptError(t, err)
			if !strings.Contains(scriptErr.Message, "disabled") {
				t.Fatalf("message = %q, want the sandbox denial", scriptErr.Message)
			}
			if res == nil || res.Value != nil {
				t.Fatalf("result = %#v, want a non-nil Result without a value", res)
			}
		})
	}

	redefine := []string{
		`Object.defineProperty(globalThis, "eval", { value: function () { return 1; } })`,
		`Object.defineProperty(globalThis, "Function", { value: function () { return 1; } })`,
		`Object.defineProperty(Object.getPrototypeOf(function () {}), "constructor", { value: 1 })`,
	}
	for _, script := range redefine {
		scriptErr := scriptError(t, mustFail(t, exec, script))
		if !strings.Contains(scriptErr.Message, "Cannot redefine property") {
			t.Fatalf("message = %q, want Cannot redefine property", scriptErr.Message)
		}
	}

	frozen := mustRun(t, exec, "[Object.isFrozen(tools), Object.isFrozen(console)].join(\",\")")
	if got := jsonValue(t, frozen.Value); got != "true,true" {
		t.Fatalf("frozen = %#v, want true,true", got)
	}
	kept := mustRun(t, exec, "tools.exec = function () { return 1; }; typeof tools.exec")
	if got := jsonValue(t, kept.Value); got != "function" {
		t.Fatalf("tools.exec = %#v, want the host function to stay in place", got)
	}
}

func TestRunConsoleFormatting(t *testing.T) {
	t.Parallel()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second})

	cases := []struct {
		name   string
		script string
		want   []string
	}{
		{"primitives", `console.log("a", 1, true, null, undefined)`, []string{"a 1 true null undefined"}},
		{"numbers", `console.log(NaN, Infinity, -0)`, []string{"NaN Infinity 0"}},
		{"object", `console.log({ a: 1, b: [1, "x"] })`, []string{`{"a":1,"b":[1,"x"]}`}},
		{"array", `console.log([1, [2, 3]])`, []string{"[1,[2,3]]"}},
		{"function", `console.log(function named() {})`, []string{"[Function]"}},
		{"arrow", `console.log(() => 1)`, []string{"[Function]"}},
		{"no arguments", `console.log()`, []string{""}},
		{"cyclic", `(() => { const o = { name: "loop" }; o.self = o; console.log(o); })()`, []string{"[object Object]"}},
		{"multiple lines", `console.log("one"); console.log("two"); console.log("three")`, []string{"one", "two", "three"}},
		{"aliases", `console.info("i"); console.warn("w"); console.error("e"); console.debug("d")`, []string{"i", "w", "e", "d"}},
		{"nested", `console.log("x", { y: { z: null } })`, []string{`x {"y":{"z":null}}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := mustRun(t, exec, tc.script)
			if len(res.Logs) != len(tc.want) {
				t.Fatalf("Logs = %#v, want %#v", res.Logs, tc.want)
			}
			for i, want := range tc.want {
				if res.Logs[i] != want {
					t.Fatalf("Logs[%d] = %q, want %q", i, res.Logs[i], want)
				}
			}
			if res.Truncated || res.SpillPath != "" || res.OutputSpillCount != 0 {
				t.Fatalf("unexpected spill: %+v", res)
			}
		})
	}
}

func TestRunES6Support(t *testing.T) {
	t.Parallel()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second})

	script := `
class Counter {
	#value = 0;
	constructor(start) { this.#value = start; }
	increment(by = 1) { this.#value += by; return this; }
	get value() { return this.#value; }
}
const { a, ...rest } = { a: 1, b: 2, c: 3 };
const spread = [...new Set([1, 2, 2, 3])];
const c = new Counter(...[4]);
c.increment(2).increment();
const map = new Map([["k", 10]]);
const maybe = undefined;
({
	sum: a + c.value + map.get("k"),
	rest: Object.keys(rest).join(","),
	spread: spread.join(","),
	template: ` + "`v=${c.value}`" + `,
	optional: maybe?.missing?.deep ?? "fallback",
	filtered: [1, 2, 3, 4].filter((n) => n % 2 === 0).map((n) => n * 10).join(","),
	forOf: (() => { let total = 0; for (const n of spread) { total += n; } return total; })(),
	regexp: /a(b)/u.exec("ab")[1],
	json: JSON.parse(JSON.stringify({ nested: [1, "two", null] })).nested.join("|"),
});
`
	value := jsonObject(t, mustRun(t, exec, script).Value)
	want := map[string]any{
		"sum":      float64(1 + 7 + 10),
		"rest":     "b,c",
		"spread":   "1,2,3",
		"template": "v=7",
		"optional": "fallback",
		"filtered": "20,40",
		"forOf":    float64(6),
		"regexp":   "b",
		"json":     "1|two|",
	}
	for key, wantValue := range want {
		if value[key] != wantValue {
			t.Fatalf("%s = %#v, want %#v", key, value[key], wantValue)
		}
	}
}

func TestRunCompletionValues(t *testing.T) {
	t.Parallel()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second})

	cases := []struct {
		name   string
		script string
		want   any
	}{
		{"undefined", `undefined`, nil},
		{"no expression", `const x = 1;`, nil},
		{"null", `null`, nil},
		{"number", `1 + 2`, float64(3)},
		{"string", `"text"`, "text"},
		{"boolean", `true`, true},
		{"array", `[1, "two", false]`, []any{float64(1), "two", false}},
		{"object", `({ a: 1 })`, map[string]any{"a": float64(1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := mustRun(t, exec, tc.script)
			if tc.want == nil {
				if res.Value != nil {
					t.Fatalf("Value = %#v, want nil", res.Value)
				}
				return
			}
			got := jsonValue(t, res.Value)
			if fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", tc.want) {
				t.Fatalf("Value = %#v, want %#v", got, tc.want)
			}
		})
	}
	res := mustRun(t, exec, `42`)
	if res.SearchCalls != 0 || res.ExecCalls != 0 || res.HostCalls != 0 {
		t.Fatalf("counters = %d/%d/%d, want zero", res.SearchCalls, res.ExecCalls, res.HostCalls)
	}
}

func TestRunScriptErrors(t *testing.T) {
	t.Parallel()
	host := &fakeHost{
		searchFn: func(context.Context, string) (any, error) {
			return nil, errors.New("search backend is down")
		},
	}
	exec := newExecutor(t, host, Config{Timeout: 5 * time.Second})

	cases := []struct {
		name    string
		script  string
		message string
	}{
		{"syntax", `const x = ;`, "SyntaxError"},
		{"reference", `missingName + 1`, "ReferenceError: missingName is not defined"},
		{"type", `null.property`, "TypeError"},
		{"throw string", `throw "boom"`, "boom"},
		{"throw error", `throw new Error("kaboom")`, "Error: kaboom"},
		{"throw object", `throw { code: 7 }`, "object"},
		{"host failure", `tools.search("q")`, "search backend is down"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := exec.Run(context.Background(), tc.script)
			scriptErr := scriptError(t, err)
			if !strings.Contains(scriptErr.Message, tc.message) {
				t.Fatalf("message = %q, want it to contain %q", scriptErr.Message, tc.message)
			}
			if scriptErr.Cause == nil {
				t.Fatal("Cause is nil, want the runtime error")
			}
			if res == nil {
				t.Fatal("Run returned a nil Result for a script error")
			}
			if res.Value != nil {
				t.Fatalf("Value = %#v, want nil", res.Value)
			}
			if runtime.GOOS != "windows" && res.Duration <= 0 {
				t.Fatalf("Duration = %v, want > 0", res.Duration)
			}
		})
	}

	// A host failure is an ordinary JavaScript exception, so a script that
	// handles it explicitly keeps running and completes successfully.
	caught := mustRun(t, exec, `
let message = "none";
try {
	tools.search("q");
} catch (err) {
	message = err.message;
}
console.log("after catch");
message;
`)
	if got := jsonValue(t, caught.Value); got != "search backend is down" {
		t.Fatalf("caught message = %#v, want the host error message", got)
	}
	if len(caught.Logs) != 1 || caught.Logs[0] != "after catch" {
		t.Fatalf("Logs = %#v, want [after catch]", caught.Logs)
	}
	if caught.SearchCalls != 1 || caught.HostCalls != 1 {
		t.Fatalf("counters = %d/%d, want 1/1", caught.SearchCalls, caught.HostCalls)
	}

	// Counters and logs of the part that ran before the failure survive.
	partial, err := exec.Run(context.Background(), `
console.log("starting");
tools.search("q");
throw new Error("stop");
`)
	scriptError(t, err)
	if partial.SearchCalls != 1 || partial.HostCalls != 1 {
		t.Fatalf("partial counters = %d/%d, want 1/1", partial.SearchCalls, partial.HostCalls)
	}
	if len(partial.Logs) != 1 || partial.Logs[0] != "starting" {
		t.Fatalf("partial Logs = %#v, want [starting]", partial.Logs)
	}
}

func TestRunHostCallLimit(t *testing.T) {
	t.Parallel()
	const limit = 3

	cases := []struct {
		name   string
		script string
	}{
		{"search loop", `
for (let i = 0; i < 10; i++) { tools.search("q" + i); }
"done";
`},
		{"mixed loop", `
for (let i = 0; i < 10; i++) {
	if (i % 2 === 0) { tools.search("q" + i); } else { tools.exec("ls", { i }); }
}
"done";
`},
		{"caught loop", `
let caught = 0;
for (let i = 0; i < 10; i++) {
	try {
		tools.exec("ls", { i });
	} catch (err) {
		caught++;
	}
}
"swallowed " + caught;
`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := &fakeHost{}
			exec := newExecutor(t, host, Config{Timeout: 5 * time.Second, MaxHostCalls: limit})
			res, err := exec.Run(context.Background(), tc.script)
			if !errors.Is(err, ErrHostCallLimit) {
				t.Fatalf("error = %v, want ErrHostCallLimit", err)
			}
			if res == nil {
				t.Fatal("Run returned a nil Result for a host call limit error")
			}
			if res.HostCalls != limit || res.SearchCalls+res.ExecCalls != limit {
				t.Fatalf("HostCalls = %d (search %d + exec %d), want %d", res.HostCalls, res.SearchCalls, res.ExecCalls, limit)
			}
			total := len(host.recordedSearches()) + len(host.recordedExecs())
			if total != limit {
				t.Fatalf("host saw %d callbacks, want %d", total, limit)
			}
		})
	}

	// The budget resets for every Run.
	host := &fakeHost{}
	exec := newExecutor(t, host, Config{Timeout: 5 * time.Second, MaxHostCalls: limit})
	for i := 0; i < 3; i++ {
		res := mustRun(t, exec, `for (let i = 0; i < 3; i++) { tools.search("q"); } "ok"`)
		if res.HostCalls != limit {
			t.Fatalf("run %d HostCalls = %d, want %d", i, res.HostCalls, limit)
		}
	}
}

func TestRunTimeoutInterruptsRunawayScript(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		script string
	}{
		{"while true", "console.log(\"before\"); while (true) {}"},
		{"for empty", "for (;;) {}"},
		{"nested loop", "while (true) { for (let i = 0; i < 2; i++) {} }"},
		{"try catch", "console.log(\"before\"); try { while (true) {} } catch (err) { console.log(\"caught\"); } console.log(\"after\");"},
		{"deep recursion", "console.log(\"before\"); (function spin() { spin(); })()"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exec := newExecutor(t, &fakeHost{}, Config{Timeout: 40 * time.Millisecond})

			started := time.Now()
			res, err := exec.Run(context.Background(), tc.script)
			elapsed := time.Since(started)

			if !errors.Is(err, ErrTimeout) {
				t.Fatalf("error = %v, want ErrTimeout", err)
			}
			if res == nil {
				t.Fatal("Run returned a nil Result for a timeout")
			}
			if res.Value != nil {
				t.Fatalf("Value = %#v, want nil", res.Value)
			}
			if elapsed > 3*time.Second {
				t.Fatalf("timed out run took %v, want it interrupted promptly", elapsed)
			}
			if res.Duration <= 0 || res.Duration > elapsed {
				t.Fatalf("Duration = %v, want it within (0, %v]", res.Duration, elapsed)
			}
			for _, line := range res.Logs {
				if line == "caught" || line == "after" {
					t.Fatalf("Logs = %#v, want the loop to stay interrupted", res.Logs)
				}
			}
			if !strings.Contains(tc.script, "before") {
				return
			}
			if len(res.Logs) != 1 || res.Logs[0] != "before" {
				t.Fatalf("Logs = %#v, want [before]", res.Logs)
			}
		})
	}
}

func TestRunTimeoutDoesNotLeakGoroutines(t *testing.T) {
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 25 * time.Millisecond})

	// Warm up so lazily started runtime goroutines do not skew the baseline.
	mustFailWith(t, exec, "while (true) {}", ErrTimeout)
	baseline := runtime.NumGoroutine()

	for i := 0; i < 10; i++ {
		mustFailWith(t, exec, "while (true) {}", ErrTimeout)
	}
	if got := waitForGoroutines(t, baseline); got > baseline {
		t.Fatalf("goroutines = %d after 10 timeouts, want at most the baseline %d", got, baseline)
	}
}

func TestRunRespectsParentContext(t *testing.T) {
	t.Parallel()
	exec := newExecutor(t, &fakeHost{}, Config{Timeout: 5 * time.Second})

	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()
		res, err := exec.Run(ctx, "while (true) {}")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if errors.Is(err, ErrTimeout) {
			t.Fatalf("error = %v, want the caller cancellation rather than ErrTimeout", err)
		}
		if res == nil {
			t.Fatal("Run returned a nil Result for a cancelled run")
		}
	})

	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		res, err := exec.Run(ctx, "while (true) {}")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
		if errors.Is(err, ErrTimeout) {
			t.Fatalf("error = %v, want the caller deadline rather than ErrTimeout", err)
		}
		if res == nil {
			t.Fatal("Run returned a nil Result for an expired deadline")
		}
	})

	t.Run("already done", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res, err := exec.Run(ctx, "1 + 1")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if res != nil {
			t.Fatalf("Result = %#v, want nil for a run that never started", res)
		}
	})
}

func TestRunConcurrentIsolation(t *testing.T) {
	t.Parallel()
	host := &fakeHost{}
	exec := newExecutor(t, host, Config{Timeout: 5 * time.Second, MaxHostCalls: 4, SpillDir: t.TempDir()})

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			src := fmt.Sprintf(`
globalThis.marker = %d;
const hit = tools.search("worker-%d");
console.log("worker", %d);
({ id: %d, query: hit.query, local: globalThis.marker });
`, id, id, id, id)
			res, err := exec.Run(context.Background(), src)
			if err != nil {
				errs <- fmt.Errorf("worker %d: %w", id, err)
				return
			}
			if res.SearchCalls != 1 || res.ExecCalls != 0 || res.HostCalls != 1 {
				errs <- fmt.Errorf("worker %d counters = %d/%d/%d", id, res.SearchCalls, res.ExecCalls, res.HostCalls)
				return
			}
			value, ok := res.Value.(map[string]any)
			if !ok {
				errs <- fmt.Errorf("worker %d value = %T", id, res.Value)
				return
			}
			if value["query"] != fmt.Sprintf("worker-%d", id) {
				errs <- fmt.Errorf("worker %d query = %#v", id, value["query"])
				return
			}
			if len(res.Logs) != 1 || res.Logs[0] != fmt.Sprintf("worker %d", id) {
				errs <- fmt.Errorf("worker %d logs = %#v", id, res.Logs)
				return
			}
			marker, err := exec.Run(context.Background(), `typeof marker`)
			if err != nil {
				errs <- fmt.Errorf("worker %d follow-up: %w", id, err)
				return
			}
			if marker.Value != "undefined" {
				errs <- fmt.Errorf("worker %d leaked state: %#v", id, marker.Value)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent run failed: %v", err)
	}
	if got := len(host.recordedSearches()); got != workers {
		t.Fatalf("host saw %d searches, want %d", got, workers)
	}
}

// mustJSON renders value as JSON for embedding in a test script.
func mustJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %#v: %v", value, err)
	}
	return string(raw)
}

// mustFail runs script and fails the test when it unexpectedly succeeds.
func mustFail(t *testing.T, exec *Executor, script string) error {
	t.Helper()
	res, err := exec.Run(context.Background(), script)
	if err == nil {
		t.Fatalf("Run(%q) succeeded with %#v, want an error", script, res)
	}
	return err
}

// mustFailWith runs script and asserts the sentinel target error.
func mustFailWith(t *testing.T, exec *Executor, script string, target error) {
	t.Helper()
	res, err := exec.Run(context.Background(), script)
	if !errors.Is(err, target) {
		t.Fatalf("Run(%q) error = %v, want %v", script, err, target)
	}
	if res == nil {
		t.Fatalf("Run(%q) returned a nil Result", script)
	}
}

package studio

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"
)

// moreCase spot-checks one language of the table: the comments it opens, the
// strings it closes, the blocks that cross lines and the words it gives a
// meaning to. The comment, block and quoted lines are checked whole: the
// tokens of the line are one token of that kind, or strings and their
// escapes.
type moreCase struct {
	// lang is the extension, name or alias the case looks the language up
	// by, so that a case also proves the language answers to it.
	lang     string
	comment  []string
	block    []string
	quoted   []string
	strings  []string
	keywords []string
	// extra holds lines whose tokens are written out, for the grammar's
	// corners: what the table's rules and tokenizers were written for.
	extra []moreLine
}

// moreLine is one line of source and the tokens it must come out as, written
// as spansText writes them.
type moreLine struct {
	src  string
	want string
}

// TestMoreLanguageHighlights checks the languages HoneyComb adds against the
// grammars their editors describe, one table for all of them.
func TestMoreLanguageHighlights(t *testing.T) {
	cases := []moreCase{
		{
			lang:     "ex",
			comment:  []string{"# a note"},
			quoted:   []string{"\"\"\"", "a doc", "\"\"\""},
			strings:  []string{"\"a b\"", "'chars'", `"with \"escape\""`},
			keywords: []string{"defmodule", "defp", "when"},
		},
		{
			lang:     "erl",
			comment:  []string{"% a note"},
			strings:  []string{"\"a b\"", "'atom'"},
			keywords: []string{"receive", "case", "end"},
		},
		{
			lang:     "hs",
			comment:  []string{"-- a note"},
			block:    []string{"{- a block", "that crosses lines -}"},
			strings:  []string{"\"a b\"", `"esc \" here"`},
			keywords: []string{"where", "deriving", "data"},
			extra: []moreLine{
				// {- -} nests, and -} inside closes one level only.
				{src: "{- a {- b -} c -} x", want: `[comment:"{- a {- b -} c -}" variable:"x"]`},
				{src: "x > y", want: `[variable:"x" operator:">" variable:"y"]`},
			},
		},
		{
			lang:     "ml",
			block:    []string{"(* a block", "that crosses lines *)"},
			strings:  []string{"\"a b\""},
			keywords: []string{"functor", "match", "let"},
			extra: []moreLine{
				// 'a is a type variable, 'c' a character literal.
				{src: "'a list", want: `[type:"'a" type:"list"]`},
				{src: "'c'", want: `[string:"'c'"]`},
			},
		},
		{
			lang:     "fs",
			comment:  []string{"// a note"},
			block:    []string{"(* a block", "that crosses lines *)"},
			strings:  []string{"\"a b\"", `@"c:\\path"`},
			keywords: []string{"member", "elif", "namespace"},
		},
		{
			lang:     "clj",
			comment:  []string{"; a note"},
			strings:  []string{"\"a b\""},
			keywords: []string{"defn", "when-let", "letfn"},
		},
		{
			lang:     "lisp",
			comment:  []string{"; a note"},
			block:    []string{"#| a block", "that crosses lines |#"},
			strings:  []string{"\"a b\""},
			keywords: []string{"defun", "lambda", "setf"},
		},
		{
			lang:     "jl",
			comment:  []string{"# a note"},
			block:    []string{"#= a block", "that crosses lines =#"},
			quoted:   []string{"\"\"\"", "a doc", "\"\"\""},
			strings:  []string{"\"a b\""},
			keywords: []string{"function", "elseif", "struct"},
		},
		{
			lang:     "pl",
			comment:  []string{"# a note"},
			strings:  []string{"\"a b\"", "'a b'"},
			keywords: []string{"my", "elsif", "sub"},
		},
		{
			lang:     "ps1",
			comment:  []string{"# a note"},
			block:    []string{"<# a block", "that crosses lines #>"},
			strings:  []string{"\"a b\"", `'it''s'`},
			keywords: []string{"function", "elseif", "param"},
		},
		{
			lang:    "bat",
			comment: []string{"REM a note", "rem a note", ":: a note", "@rem a note"},
			strings: []string{"\"a b\""},
			extra: []moreLine{
				// REM inside a word is a word, not the comment.
				{src: "echo REMOVE", want: `[keyword:"echo" variable:"REMOVE"]`},
				{src: "set X=%Y%", want: `[keyword:"set" variable:"X" punctuation:"=" variable:"%Y%"]`},
				{src: "@echo off", want: `[punctuation:"@" keyword:"echo" variable:"off"]`},
			},
		},
		{
			lang:     "groovy",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"a b\"", "'a b'"},
			keywords: []string{"def", "dependencies", "plugins"},
		},
		{
			lang:     "cmake",
			comment:  []string{"# a note"},
			block:    []string{"#[[ a block", "that crosses lines ]]"},
			strings:  []string{"\"a b\""},
			keywords: []string{"project", "add_executable", "endforeach"},
		},
		{
			lang:    "tex",
			comment: []string{"% a note"},
			extra: []moreLine{
				{src: `\section{Title}`, want: `[keyword:"\\section" punctuation:"{" punctuation:"}"]`},
				// A percent after a backslash is the character itself.
				{src: `50\% of it % a note`, want: `[keyword:"\\%" comment:"% a note"]`},
			},
		},
		{
			lang:     "vsh",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"'a b'", "r'raw'"},
			keywords: []string{"mut", "pub", "struct"},
		},
		{
			lang:     "sol",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"a b\""},
			keywords: []string{"pragma", "contract", "modifier"},
		},
		{
			lang:     "nim",
			comment:  []string{"# a note"},
			block:    []string{"#[ a block", "that crosses lines ]#"},
			strings:  []string{"\"a b\"", `r"raw"`},
			keywords: []string{"proc", "elif", "iterator"},
		},
		{
			lang:     "cr",
			comment:  []string{"# a note"},
			strings:  []string{"\"a b\""},
			keywords: []string{"def", "elsif", "module"},
		},
		{
			lang:     "odin",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"a b\"", "`raw`"},
			keywords: []string{"proc", "foreign", "fallthrough"},
		},
		{
			lang:     "gleam",
			comment:  []string{"// a note"},
			strings:  []string{"\"a b\""},
			keywords: []string{"fn", "opaque", "todo"},
		},
		{
			lang:     "elm",
			comment:  []string{"-- a note"},
			block:    []string{"{- a block", "that crosses lines -}"},
			strings:  []string{"\"a b\"", "'a'"},
			keywords: []string{"exposing", "port", "infix"},
		},
		{
			lang:     "d",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"a b\"", `r"raw"`, "`raw`"},
			keywords: []string{"unittest", "foreach", "nothrow"},
			extra: []moreLine{
				// /+ +/ is the comment that nests.
				{src: "/+ a /+ b +/ c +/ x", want: `[comment:"/+ a /+ b +/ c +/" variable:"x"]`},
			},
		},
		{
			lang:     "f90",
			comment:  []string{"! a note"},
			strings:  []string{"'a b'", "\"a b\"", `'it''s'`},
			keywords: []string{"subroutine", "ENDDO", "implicit"},
			extra: []moreLine{
				{src: "x = 'it''s' ! a note", want: `[variable:"x" operator:"=" string:"'it''s'" comment:"! a note"]`},
			},
		},
		{
			lang:     "pas",
			comment:  []string{"// a note"},
			block:    []string{"{ a block", "that crosses lines }"},
			strings:  []string{"'a b'", `'it''s'`},
			keywords: []string{"BEGIN", "procedure", "resourcestring"},
			extra: []moreLine{
				{src: "(* a note *)", want: `[comment:"(* a note *)"]`},
			},
		},
		{
			lang:     "ada",
			comment:  []string{"-- a note"},
			strings:  []string{"\"a b\"", `"he said ""hi"""`},
			keywords: []string{"subtype", "requeue", "BEGIN"},
		},
		{
			lang:     "asm",
			comment:  []string{"; a note"},
			strings:  []string{"\"a b\""},
			keywords: []string{"mov", "JNZ", "syscall"},
		},
		{
			lang:     "glsl",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"a b\""},
			keywords: []string{"uniform", "precision", "layout"},
		},
		{
			lang:     "hlsl",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"a b\""},
			keywords: []string{"cbuffer", "technique", "unroll"},
		},
		{
			lang:     "wgsl",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			keywords: []string{"continuing", "override", "fn"},
			extra: []moreLine{
				{src: "@location(0) x", want: `[meta:"@location" punctuation:"(" number:"0" punctuation:")" variable:"x"]`},
			},
		},
		{
			lang:     "metal",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"a b\""},
			keywords: []string{"kernel", "vertex", "typename"},
		},
		{
			lang:     "prisma",
			comment:  []string{"// a note"},
			strings:  []string{"\"a b\""},
			keywords: []string{"model", "generator", "datasource"},
			extra: []moreLine{
				{src: `provider = "postgresql"`, want: `[property:"provider" operator:"=" string:"\"postgresql\""]`},
			},
		},
		{
			lang:     "bzl",
			comment:  []string{"# a note"},
			quoted:   []string{"\"\"\"", "a doc", "\"\"\""},
			strings:  []string{"\"a b\""},
			keywords: []string{"load", "def", "lambda"},
		},
		{
			lang:     "just",
			comment:  []string{"# a note"},
			quoted:   []string{"\"\"\"", "a doc", "\"\"\""},
			strings:  []string{"\"a b\"", "'a b'"},
			keywords: []string{"alias", "unexport", "mod"},
		},
		{
			lang:     "nu",
			comment:  []string{"# a note"},
			strings:  []string{"\"a b\"", "'a b'"},
			keywords: []string{"def", "match", "mut"},
		},
		{
			lang:     "cue",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			quoted:   []string{"\"\"\"", "a doc", "\"\"\""},
			strings:  []string{"\"a b\""},
			keywords: []string{"package", "import", "let"},
		},
		{
			lang:     "verilog",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"a b\""},
			keywords: []string{"endmodule", "always_ff", "posedge"},
		},
		{
			lang:     "vhdl",
			comment:  []string{"-- a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"a b\""},
			keywords: []string{"ARCHITECTURE", "downto", "signal"},
		},
		{
			lang:     "gomod",
			comment:  []string{"// a note"},
			block:    []string{"/* a block", "that crosses lines */"},
			strings:  []string{"\"example.com/m\"", "`raw`"},
			keywords: []string{"module", "require", "toolchain"},
		},
		{
			lang:    "gitignore",
			comment: []string{"# a note"},
			extra: []moreLine{
				{src: "!keep.log", want: `[operator:"!" variable:"keep" punctuation:"." property:"log"]`},
			},
		},
		{
			lang:    "dotenv",
			comment: []string{"# a note"},
			strings: []string{"\"a b\"", "'a b'"},
			extra: []moreLine{
				{src: "KEY=value", want: `[property:"KEY" operator:"=" variable:"value"]`},
				{src: "export KEY=value", want: `[keyword:"export" property:"KEY" operator:"=" variable:"value"]`},
			},
		},
		{
			lang:    "mcfunction",
			comment: []string{"# a note"},
			extra: []moreLine{
				{src: "execute as @a run say hi", want: `[keyword:"execute" variable:"as" meta:"@a" keyword:"run" keyword:"say" variable:"hi"]`},
			},
		},
		{
			lang:     "astro",
			comment:  []string{"// a note"},
			block:    []string{"<!-- a block", "that crosses lines -->"},
			strings:  []string{"\"a b\""},
			keywords: []string{"interface", "typeof", "await"},
		},
	}
	if len(cases) < 40 {
		t.Fatalf("cases = %d, want a case for every language the table adds", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			lang := languageNamed(tc.lang)
			if lang == nil {
				t.Fatalf("languageNamed(%q) = nil", tc.lang)
			}
			for _, line := range tc.comment {
				wantOneKind(t, lang, line, editor.TokenComment)
			}
			if len(tc.block) > 0 {
				wantEveryLine(t, lang, tc.block, editor.TokenComment)
			}
			if len(tc.quoted) > 0 {
				wantEveryLine(t, lang, tc.quoted, editor.TokenString)
			}
			for _, line := range tc.strings {
				spans := tokenizeChecked(t, lang, line)
				for _, span := range spans[0] {
					if span.kind != editor.TokenString && span.kind != editor.TokenEscape {
						t.Errorf("%q: token %s is not a string", line, spansText([]tokenSpan{span}))
					}
				}
				if len(spans[0]) == 0 {
					t.Errorf("%q: no string token", line)
				}
			}
			for _, line := range tc.keywords {
				wantOneKind(t, lang, line, editor.TokenKeyword)
			}
			for _, extra := range tc.extra {
				spans := tokenizeChecked(t, lang, extra.src)
				if got := spansText(visibleSpans(spans[0])); got != extra.want {
					t.Errorf("%q: tokens = %s, want %s", extra.src, got, extra.want)
				}
			}
		})
	}
}

// wantEveryLine checks that each line of a block, its state carried from the
// line before as the editor paints it, is one token of kind covering all of
// it.
func wantEveryLine(t *testing.T, lang *editor.Language, lines []string, kind editor.TokenKind) {
	t.Helper()
	spans := tokenizeChecked(t, lang, strings.Join(lines, "\n"))
	for n, line := range spans {
		if len(line) != 1 || line[0].kind != kind {
			t.Errorf("%q in %s: tokens = %s, want one %s", lines[n], lang.Name, spansText(line), kindName(kind))
		}
	}
}

// wantOneKind checks that a line is one token of kind covering all of it.
func wantOneKind(t *testing.T, lang *editor.Language, line string, kind editor.TokenKind) {
	t.Helper()
	spans := tokenizeChecked(t, lang, line)
	if len(spans[0]) != 1 || spans[0][0].kind != kind {
		t.Errorf("%q in %s: tokens = %s, want one %s", line, lang.Name, spansText(spans[0]), kindName(kind))
	}
}

// tokenizeChecked tokenizes src in lang, a line at a time with the state
// carried along as the editor paints it, and checks that the tokens tile each
// line: the first starts at the line's start, each starts where the one
// before ended, their ends rise, and the last ends at the line's end.
func tokenizeChecked(t *testing.T, lang *editor.Language, src string) [][]tokenSpan {
	t.Helper()
	if lang == nil || lang.Tokenizer == nil {
		t.Fatal("language has no tokenizer")
	}
	lines := strings.Split(src, "\n")
	tokens := make([]editor.Token, 0, 16)
	out := make([][]tokenSpan, 0, len(lines))
	var state uint64
	for n, line := range lines {
		tokens, state = lang.Tokenizer.Tokenize(line, state, tokens[:0])
		spans := make([]tokenSpan, 0, len(tokens))
		start := 0
		for _, token := range tokens {
			if token.End <= start || token.End > len(line) {
				t.Fatalf("line %d %q: token ends at %d, want it after %d and at most %d", n+1, line, token.End, start, len(line))
			}
			spans = append(spans, tokenSpan{text: line[start:token.End], kind: token.Kind})
			start = token.End
		}
		if start != len(line) {
			t.Fatalf("line %d %q: tokens cover %d of %d bytes", n+1, line, start, len(line))
		}
		out = append(out, spans)
	}
	return out
}

// TestMoreLanguagesBuildAll checks that every row of the table builds a
// language the editor can tokenize with, and that none of them is dropped.
func TestMoreLanguagesBuildAll(t *testing.T) {
	rows := moreLanguageRows()
	if len(rows) < 40 {
		t.Fatalf("rows = %d, want the languages MyGo leaves out", len(rows))
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		lang := row.language()
		if lang == nil {
			t.Errorf("language %s: the editor's lexer refused its rules", row.name)
			continue
		}
		if lang.Name != row.name || lang.Tokenizer == nil {
			t.Errorf("language %s: built %q with tokenizer %v", row.name, lang.Name, lang.Tokenizer != nil)
		}
		key := strings.ToLower(row.name)
		if seen[key] {
			t.Errorf("language %s is in the table twice", row.name)
		}
		seen[key] = true
		for _, extension := range row.extensions {
			if !strings.HasPrefix(extension, ".") || strings.ToLower(extension) != extension {
				t.Errorf("language %s: extension %q is not a lower case extension", row.name, extension)
			}
		}
	}
	if got, want := len(moreLanguages().list), len(rows); got != want {
		t.Errorf("the table built %d of %d languages", got, want)
	}
	if moreLanguages() != moreLanguages() {
		t.Error("the table is built again on a second lookup")
	}
}

// TestMoreLanguageLookup checks that a file, a fence tag and a #! line find
// the languages HoneyComb adds, and that the languages MyGo ships still
// resolve to exactly what MyGo resolves them to.
func TestMoreLanguageLookup(t *testing.T) {
	files := []struct {
		path string
		want string
	}{
		{"lib/demo.ex", "Elixir"},
		{"mix.exs", "Elixir"},
		{"src/app.erl", "Erlang"},
		{"src/Main.hs", "Haskell"},
		{"src/lexer.ml", "OCaml"},
		{"src/Program.fs", "F#"},
		{"src/core.cljc", "Clojure"},
		{"data/config.edn", "Clojure"},
		{"init.el", "Lisp"},
		{"src/analysis.jl", "Julia"},
		{"script.pm", "Perl"},
		{"tools/build.ps1", "PowerShell"},
		{"tools/build.cmd", "Batch"},
		{"build.gradle", "Groovy"},
		{"Jenkinsfile", "Groovy"},
		{"CMakeLists.txt", "CMake"},
		{"cmake/Modules.cmake", "CMake"},
		{"docs/paper.tex", "LaTeX"},
		{"contracts/Vault.sol", "Solidity"},
		{"src/main.nim", "Nim"},
		{"src/app.cr", "Crystal"},
		{"src/app.odin", "Odin"},
		{"src/app.gleam", "Gleam"},
		{"src/Main.elm", "Elm"},
		{"src/app.d", "D"},
		{"src/solver.f90", "Fortran"},
		{"src/unit.pas", "Pascal"},
		{"src/pkg.ads", "Ada"},
		{"boot/start.s", "Assembly"},
		{"shaders/main.vert", "GLSL"},
		{"shaders/post.hlsl", "HLSL"},
		{"shaders/blur.wgsl", "WGSL"},
		{"shaders/kernel.metal", "Metal"},
		{"prisma/schema.prisma", "Prisma"},
		{"BUILD.bazel", "Starlark"},
		{"tools/Tiltfile", "Starlark"},
		{"justfile", "Just"},
		{"config.nu", "Nushell"},
		{"schema.cue", "CUE"},
		{"rtl/top.v", verilogLanguageName},
		{"rtl/top.sv", verilogLanguageName},
		{"rtl/alu.vhdl", "VHDL"},
		{"go.mod", "Go Module"},
		{"go.work", "Go Module"},
		{".gitignore", "Ignore"},
		{"deploy/.dockerignore", "Ignore"},
		{".env.example", "Dotenv"},
		{"data/functions.mcfunction", "Minecraft Function"},
		{"src/pages/index.astro", "Astro"},
	}
	for _, tc := range files {
		lang := languageForPath(tc.path)
		if lang == nil {
			t.Errorf("languageForPath(%q) = nil, want %s", tc.path, tc.want)
			continue
		}
		if lang.Name != tc.want {
			t.Errorf("languageForPath(%q) = %s, want %s", tc.path, lang.Name, tc.want)
		}
	}
	tags := map[string]string{
		"ps1": "PowerShell", "hs": "Haskell", "ex": "Elixir", "clj": "Clojure",
		"jl": "Julia", "sol": "Solidity", "ml": "OCaml", "fs": "F#", "erl": "Erlang",
		"pl": "Perl", "bat": "Batch", "gradle": "Groovy", "cmake": "CMake",
		"tex": "LaTeX", "nim": "Nim", "cr": "Crystal", "odin": "Odin", "gleam": "Gleam",
		"elm": "Elm", "d": "D", "fortran": "Fortran", "pas": "Pascal", "ada": "Ada",
		"asm": "Assembly", "glsl": "GLSL", "hlsl": "HLSL", "wgsl": "WGSL",
		"metal": "Metal", "prisma": "Prisma", "bzl": "Starlark", "just": "Just",
		"nu": "Nushell", "cue": "CUE", "verilog": "Verilog", "vhdl": "VHDL",
		"gomod": "Go Module", "gitignore": "Ignore", "dotenv": "Dotenv",
		"mcfunction": "Minecraft Function", "astro": "Astro", "vlang": vLanguageName,
	}
	for tag, want := range tags {
		lang := languageNamed(tag)
		if lang == nil || lang.Name != want {
			got := "nil"
			if lang != nil {
				got = lang.Name
			}
			t.Errorf("languageNamed(%q) = %s, want %s", tag, got, want)
		}
		if fence := languageForFence(tag); fence == nil || fence.Name != want {
			t.Errorf("languageForFence(%q) is not %s", tag, want)
		}
	}
	// MyGo's languages, by name, by fence tag and by file, are still MyGo's:
	// the table adds to them and never takes one over.
	for _, lang := range editor.Languages() {
		if got := languageNamed(lang.Name); got != editor.LanguageNamed(lang.Name) {
			t.Errorf("languageNamed(%q) = %v, want MyGo's", lang.Name, got)
		}
		for _, extension := range lang.Extensions {
			if got, want := languageForPath("file"+extension), editor.LanguageFor("file"+extension); got != want {
				t.Errorf("languageForPath(%q) = %v, want MyGo's", "file"+extension, got)
			}
		}
		for _, name := range lang.Filenames {
			if got, want := languageForPath(name), editor.LanguageFor(name); got != want {
				t.Errorf("languageForPath(%q) = %v, want MyGo's", name, got)
			}
		}
	}
	for _, alias := range []string{
		"golang", "js", "node", "mjs", "cjs", "ts", "py", "python3", "sh", "bash",
		"zsh", "console", "shellscript", "fish", "yml", "eruby", "terraform", "md",
		"rs", "cpp", "cc", "cxx", "objc", "objective-c", "objectivec", "cs", "csharp",
		"kt", "rb", "patch", "udiff", "docker", "make", "mk", "svg", "plist", "jsonc",
		"json5", "postgres", "postgresql", "mysql", "sqlite", "plsql", "ini", "cfg",
		"conf", "proto", "scss", "less",
	} {
		if got, want := languageNamed(alias), editor.LanguageNamed(alias); got != want {
			t.Errorf("languageNamed(%q) = %v, want MyGo's", alias, got)
		}
	}
}

// TestMoreLanguageText checks that a #! line names a language HoneyComb adds,
// and that a .v file reads as the V language when its text says so and as
// Verilog when it does not.
func TestMoreLanguageText(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"script", "#!/usr/bin/env elixir\nIO.puts(1)\n", "Elixir"},
		{"script", "#!/usr/bin/env -S perl -w\n", "Perl"},
		{"script", "#!/usr/bin/runghc\n", "Haskell"},
		{"script", "#!/usr/bin/julia\n", "Julia"},
		{"script", "#!/usr/bin/env pwsh\n", "PowerShell"},
		{"script", "#!/usr/bin/env python3\nprint(1)\n", "Python"},
		{"main.ex", "defmodule Demo do\n", "Elixir"},
		{"app.v", "module main\n\nfn main() {\n\tprintln('hello')\n}\n", vLanguageName},
		{"app.v", "import os\n\nfn main() {\n\tos.getenv('HOME')\n}\n", vLanguageName},
		{"board.v", "module counter(input wire clk);\nendmodule\n", verilogLanguageName},
		{"board.v", "`timescale 1ns/1ps\nmodule counter;\nendmodule\n", verilogLanguageName},
	}
	for _, tc := range cases {
		lang := languageForText(tc.name, tc.text)
		if lang == nil {
			t.Errorf("languageForText(%q, %q) = nil, want %s", tc.name, tc.text, tc.want)
			continue
		}
		if lang.Name != tc.want {
			t.Errorf("languageForText(%q, %q) = %s, want %s", tc.name, tc.text, lang.Name, tc.want)
		}
	}
	// A name alone still gives .v to Verilog, and its text may give it to V.
	if got := languageForPath("app.v"); got == nil || got.Name != verilogLanguageName {
		t.Errorf("languageForPath(\"app.v\") = %v, want %s", got, verilogLanguageName)
	}
	if got := languageForPath("app.vsh"); got == nil || got.Name != vLanguageName {
		t.Errorf("languageForPath(\"app.vsh\") = %v, want %s", got, vLanguageName)
	}
}

// TestMoreLanguageLargeFileHighlights checks that a long file is highlighted
// in the time a draw can wait for, one line after another with the state the
// language carries.
func TestMoreLanguageLargeFileHighlights(t *testing.T) {
	const lines = 10000
	cases := []struct {
		lang string
		line string
	}{
		{"hs", "import Data.List -- a note \"and a string\" x"},
		{"ex", "  defp step(acc) do # a note"},
		{"bat", "echo REMOVE %PATH%"},
		{"tex", "\\section{Title} % a note"},
	}
	for _, tc := range cases {
		lang := languageNamed(tc.lang)
		if lang == nil || lang.Tokenizer == nil {
			t.Fatalf("languageNamed(%q) has no tokenizer", tc.lang)
		}
		src := strings.Repeat(tc.line+"\n", lines)
		start := time.Now()
		tokens := make([]editor.Token, 0, 32)
		var state uint64
		painted := 0
		for _, line := range strings.Split(src, "\n") {
			tokens, state = lang.Tokenizer.Tokenize(line, state, tokens[:0])
			painted += len(tokens)
		}
		elapsed := time.Since(start)
		if painted == 0 {
			t.Errorf("%s: %d lines painted no tokens", lang.Name, lines)
		}
		if elapsed > 2*time.Second {
			t.Errorf("%s: %d lines took %s, want a draw's wait at most", lang.Name, lines, elapsed)
		}
		t.Logf("%s: %d lines in %s", lang.Name, lines, elapsed)
	}
}

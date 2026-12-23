package studio

import (
	"path"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui/editor"
)

// MyGo ships the languages most code is written in (ui/syntax/languages.go):
// Go, JavaScript, TypeScript, JSON, Python, Rust, C, C++, Java, Kotlin, Scala,
// Swift, Dart, C#, Shell, YAML, TOML, SQL, R, Ruby, Lua, PHP, CSS, HTML, XML,
// Markdown, Diff, Dockerfile, Makefile, Protobuf, GraphQL, Zig, Nix, HCL, ERB,
// Jinja and Svelte. HoneyComb adds the ones it leaves out - Blood, with a
// tokenizer of its own in language.go, and the languages of the table below -
// ahead of MyGo's. A file, a fence tag or a name that asks for one of MyGo's
// languages still resolves to exactly what MyGo resolves it to.
//
// A row of the table is one language: the names, files, shebang programs and
// fence tags that ask for it, and the rules the editor's lexer highlights it
// by. Most languages are rules, being the comments they open, the strings they
// close and the words they give a meaning to; a grammar those rules can't
// follow, as Batch's REM or LaTeX's backslash commands, tokenizes its lines
// itself.
//
// The table is built on first use rather than at startup, and once: a lookup
// reads the maps built with it, so drawing a file never rebuilds it.
//
// Two names belong to MyGo's languages and are left to them: .vue files and
// Vue fences stay HTML, whose markup Highlighter MyGo keeps to itself, and
// .tf, .tfvars and terraform stay HCL, as MyGo's alias for it says. Objective-C
// (.m, .mm) stays C++, and .properties stays TOML, as MyGo resolves them.

// moreLanguage is one language of HoneyComb's table.
type moreLanguage struct {
	// name is the language's name, which a language name and a fence tag
	// ask for, ignoring case.
	name string
	// extensions and filenames find the language of a file by its name,
	// the way MyGo's LanguageFor finds the languages it ships.
	extensions []string
	filenames  []string
	// interpreters are the programs a script's #! line runs it with, as
	// "elixir" or "runghc".
	interpreters []string
	// aliases are the other names a fence tag asks for the language by, as
	// "hs" for Haskell or "ps1" for PowerShell.
	aliases []string
	// lineComment and blockComment are the comments the language's editors
	// comment with, which the editor's comment toggle uses.
	lineComment  string
	blockComment [2]string
	// rules are what the editor's lexer highlights the language by, and
	// tokenize, for a grammar the rules can't follow, the line-at-a-time
	// tokenizer that takes their place.
	rules    editor.LexerRules
	tokenize editor.TokenizerFunc
	// tabSize is the indentation the language's files usually have: two
	// spaces without one.
	tabSize int
}

// language describes the row's language to the editor, or returns nil for
// rules the editor's lexer can't follow. The rows are constants, and the tests
// of this package prove that each of them builds.
func (row moreLanguage) language() *editor.Language {
	var tokenizer editor.Tokenizer
	if row.tokenize != nil {
		tokenizer = row.tokenize
	} else {
		lexer, err := editor.NewLexer(row.rules)
		if err != nil {
			return nil
		}
		tokenizer = lexer
	}
	tabSize := row.tabSize
	if tabSize == 0 {
		tabSize = 2
	}
	return &editor.Language{
		Name:         row.name,
		Extensions:   row.extensions,
		Filenames:    row.filenames,
		Interpreters: row.interpreters,
		LineComment:  row.lineComment,
		BlockComment: row.blockComment,
		Brackets:     moreBrackets,
		AutoClose:    moreAutoClose,
		TabSize:      tabSize,
		Tokenizer:    tokenizer,
	}
}

// moreBrackets and moreAutoClose are the brackets the editor matches and the
// closing it types for the table's languages: most of them are alike in their
// (), [] and {}, and in quoting their strings.
var moreBrackets = []editor.BracketPair{
	{Open: "(", Close: ")"},
	{Open: "[", Close: "]"},
	{Open: "{", Close: "}"},
}

// moreAutoClose closes the brackets and the quotes above as they are typed.
var moreAutoClose = []editor.BracketPair{
	{Open: "(", Close: ")"},
	{Open: "[", Close: "]"},
	{Open: "{", Close: "}"},
	{Open: "\"", Close: "\"", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
	{Open: "'", Close: "'", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
}

// moreLanguages is the table, built on the first lookup and once.
var moreLanguages = sync.OnceValue(newMoreLanguageSet)

// moreLanguageSet is the table with the maps that find a language by the name
// of a file, a fence tag or a shebang program: a lookup reads them, and
// nothing is scanned or built again while drawing.
type moreLanguageSet struct {
	list          []*editor.Language
	byExtension   map[string]*editor.Language
	byFilename    map[string]*editor.Language
	byName        map[string]*editor.Language
	byLangName    map[string]*editor.Language
	byInterpreter map[string]*editor.Language
}

// newMoreLanguageSet builds the table, skipping a row whose rules the editor's
// lexer can't follow.
func newMoreLanguageSet() *moreLanguageSet {
	rows := moreLanguageRows()
	set := &moreLanguageSet{
		list:          make([]*editor.Language, 0, len(rows)),
		byExtension:   make(map[string]*editor.Language, len(rows)),
		byFilename:    make(map[string]*editor.Language, len(rows)),
		byName:        make(map[string]*editor.Language, len(rows)*3),
		byLangName:    make(map[string]*editor.Language, len(rows)),
		byInterpreter: make(map[string]*editor.Language, len(rows)),
	}
	for _, row := range rows {
		lang := row.language()
		if lang == nil {
			continue
		}
		set.list = append(set.list, lang)
		set.byName[strings.ToLower(row.name)] = lang
		set.byLangName[strings.ToLower(row.name)] = lang
		for _, alias := range row.aliases {
			set.byName[strings.ToLower(alias)] = lang
		}
		for _, extension := range row.extensions {
			set.byExtension[strings.ToLower(extension)] = lang
			set.byName[strings.ToLower(strings.TrimPrefix(extension, "."))] = lang
		}
		for _, name := range row.filenames {
			set.byFilename[name] = lang
		}
		for _, program := range row.interpreters {
			set.byInterpreter[strings.ToLower(program)] = lang
		}
	}
	return set
}

// forPath returns the language of a file the table knows by its name, or nil.
func (set *moreLanguageSet) forPath(name string) *editor.Language {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	if lang, ok := set.byFilename[base]; ok {
		return lang
	}
	if lang, ok := set.byExtension[strings.ToLower(path.Ext(base))]; ok {
		return lang
	}
	return nil
}

// moreLanguageForPath returns the language of a file the table knows by its
// name, or nil.
func moreLanguageForPath(name string) *editor.Language {
	return moreLanguages().forPath(name)
}

// moreLanguageNamed returns the language the table knows by a name, an
// extension or an alias a fence tag uses, or nil.
func moreLanguageNamed(name string) *editor.Language {
	return moreLanguages().byName[strings.ToLower(strings.TrimSpace(name))]
}

// vLanguageName is the name the table knows the V language by. V and Verilog
// both name their files .v, so the table claims the extension for Verilog and
// gives a .v file to V when the text reads like V.
const (
	vLanguageName       = "V"
	verilogLanguageName = "Verilog"
)

// moreLanguageForText returns the language of a file the table knows by its
// name or, where the name alone can't tell, by the text: a .v file that reads
// like the V language rather than Verilog, or a script whose #! line names a
// language of the table.
func moreLanguageForText(name, text string) *editor.Language {
	set := moreLanguages()
	if strings.EqualFold(path.Ext(name), ".v") && looksLikeV(text) {
		return set.byLangName[strings.ToLower(vLanguageName)]
	}
	if lang := set.forPath(name); lang != nil {
		return lang
	}
	if program := moreShebangProgram(text); program != "" {
		return set.byInterpreter[program]
	}
	return nil
}

// looksLikeV reports whether text is the V language rather than Verilog. V
// declares a main with fn, prints with println and imports modules, where
// Verilog declares a module, drives wires and ends them with endmodule.
func looksLikeV(text string) bool {
	const sniff = 4096
	if len(text) > sniff {
		text = text[:sniff]
	}
	for _, marker := range []string{"endmodule", "always @", "always_ff", "always_comb", "`timescale", "input wire", "output wire"} {
		if strings.Contains(text, marker) {
			return false
		}
	}
	for _, marker := range []string{"fn main(", "fn (", "println(", "import os", "pub fn ", "mut ", "module main"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// moreShebangProgram returns the program the #! line opening text runs, as
// "elixir" for "#!/usr/bin/env elixir" or "perl" for "#!/usr/bin/perl5", or
// "" when text opens with no #! line.
func moreShebangProgram(text string) string {
	line, ok := strings.CutPrefix(text, "#!")
	if !ok {
		return ""
	}
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	program := path.Base(fields[0])
	if program == "env" {
		program = ""
		for _, field := range fields[1:] {
			if !strings.HasPrefix(field, "-") && !strings.Contains(field, "=") {
				program = path.Base(field)
				break
			}
		}
	}
	return strings.ToLower(strings.TrimRight(program, "0123456789."))
}

// moreOperators are the characters most languages spell their operators with.
const moreOperators = "+-*/%=<>!&|^~?:"

// moreWords makes the table of the words a language gives a meaning to: each
// string lists words of the kind the constant before it names, as
//
//	moreWords(editor.TokenKeyword, "if else", editor.TokenConstant, "true")
func moreWords(kinds ...any) map[string]editor.TokenKind {
	words := make(map[string]editor.TokenKind, 32)
	kind := editor.TokenText
	for _, entry := range kinds {
		switch entry := entry.(type) {
		case editor.TokenKind:
			kind = entry
		case string:
			for _, word := range strings.Fields(entry) {
				words[word] = kind
			}
		}
	}
	return words
}

// moreTokens collects the tokens of one line in order, each from where the
// token before it ended, the way the editor's lexer gives them.
type moreTokens struct {
	line   string
	tokens []editor.Token
	pos    int
}

// add appends a token of kind ending at end, and nothing when the token
// before still ends there or past it.
func (t *moreTokens) add(end int, kind editor.TokenKind) {
	if end <= t.pos {
		return
	}
	if n := len(t.tokens); n > 0 && t.tokens[n-1].Kind == kind {
		t.tokens[n-1].End = end
	} else {
		t.tokens = append(t.tokens, editor.Token{End: end, Kind: kind})
	}
	t.pos = end
}

// fill appends the text between the token before and start as plain text.
func (t *moreTokens) fill(start int) {
	if start > t.pos {
		t.add(start, editor.TokenText)
	}
}

// plain appends the rest of the line as plain text.
func (t *moreTokens) plain() {
	t.fill(len(t.line))
}

// moreLanguageRows is the table of the languages HoneyComb adds. Adding a
// language is another row here, or a tokenizer of its own for a grammar the
// editor's lexer rules can't follow.
func moreLanguageRows() []moreLanguage {
	return []moreLanguage{
		{
			// Elixir's comments run from # to the end of the line, and its
			// strings interpolate #{`...`}: #{} holds code.
			name:         "Elixir",
			extensions:   []string{".ex", ".exs"},
			interpreters: []string{"elixir"},
			aliases:      []string{"ex", "exs"},
			lineComment:  "#",
			rules: editor.LexerRules{
				LineComments: []string{"#"},
				Strings: []editor.StringRule{
					{Open: "\"\"\"", Close: "\"\"\"", Escape: '\\', Multiline: true, InterpolationOpen: "#{", InterpolationClose: "}"},
					{Open: "\"", Close: "\"", Escape: '\\', InterpolationOpen: "#{", InterpolationClose: "}"},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "after alias and begin case catch cond def defdelegate defexception defguard defguardp defimpl defmacro defmacrop defmodule defoverridable defp defprotocol defstruct do else end fn for if import in not or quote raise receive require rescue reraise try unless unquote use when with",
					editor.TokenConstant, "true false nil",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators,
			},
		},
		{
			// Erlang comments run from % to the end of the line, and its
			// strings are quoted with either quote.
			name:         "Erlang",
			extensions:   []string{".erl", ".hrl", ".escript"},
			interpreters: []string{"escript", "erl"},
			aliases:      []string{"erl"},
			lineComment:  "%",
			tabSize:      4,
			rules: editor.LexerRules{
				LineComments: []string{"%"},
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "after and andalso begin bnot bor bsl bsr bxor case catch cond div else end fun if let not of orelse or receive rem try when xor",
					editor.TokenConstant, "true false undefined",
				),
				Calls:     true,
				Operators: "+-*/=<>!|&^:",
			},
		},
		{
			// Haskell comments with -- to the end of a line, and with {- -},
			// which nests; its strings escape, and its types are capitalized.
			name:         "Haskell",
			extensions:   []string{".hs", ".lhs"},
			interpreters: []string{"runghc", "runhaskell", "ghc"},
			aliases:      []string{"hs"},
			lineComment:  "--",
			blockComment: [2]string{"{-", "-}"},
			rules: editor.LexerRules{
				LineComments:  []string{"--"},
				BlockComments: [][2]string{{"{-", "-}"}},
				NestComments:  true,
				Strings:       []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "as case class data default deriving do else foreign hiding if import in infix infixl infixr instance let mdo module newtype of proc qualified rec then type where",
					editor.TokenType, "Bool Char Double Either Float IO Int Integer Maybe Ordering String Word",
					editor.TokenConstant, "True False Nothing Just",
				),
				CapitalTypes: true,
				Operators:    moreOperators + "$.#@%",
			},
		},
		{
			// OCaml comments with (* *) over lines, which nests, and has no
			// line comment; its strings escape, and its 'a are type
			// variables while 'c' is a character.
			name:         "OCaml",
			extensions:   []string{".ml", ".mli", ".mll", ".mly"},
			interpreters: []string{"ocaml", "utop"},
			aliases:      []string{"ml"},
			blockComment: [2]string{"(*", "*)"},
			rules: editor.LexerRules{
				BlockComments: [][2]string{{"(*", "*)"}},
				NestComments:  true,
				Strings:       []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}, {Open: "'", Close: "'", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "and as assert asr begin class constraint do done downto else end exception external for fun function functor if in include inherit initializer land lazy let lor lsl lsr lxor match method mod module mutable new nonrec object of open or private rec sig struct then to try type val virtual when while with",
					editor.TokenType, "bool char float int int32 int64 list option string unit array bytes",
					editor.TokenConstant, "true false None Some",
				),
				Lifetimes:    true,
				CapitalTypes: true,
				Calls:        true,
				Operators:    "+-*/=<>!&|^~?:%$@",
			},
		},
		{
			// F# comments with // and with (* *), which nests; its strings
			// are ordinary, verbatim with @"..." and triple-quoted.
			name:         "F#",
			extensions:   []string{".fs", ".fsi", ".fsx"},
			aliases:      []string{"fs", "fsharp", "fsx"},
			lineComment:  "//",
			blockComment: [2]string{"(*", "*)"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"(*", "*)"}},
				NestComments:  true,
				Strings: []editor.StringRule{
					{Open: "\"\"\"", Close: "\"\"\"", Escape: '\\', Multiline: true},
					{Open: "@\"", Close: "\"", Escape: 0},
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "abstract and as assert base begin class default delegate do done downcast downto elif else end exception extern finally fixed for fun function global if in inherit inline interface internal lazy let match member module mutable namespace new not null of open or override private public rec return select static struct then to try type upcast use val void when while with yield",
					editor.TokenType, "bool byte char decimal double float32 int int16 int32 int64 obj sbyte single string uint16 uint32 uint64 unit",
					editor.TokenConstant, "true false None Some",
				),
				Lifetimes:    true,
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators + "$@%",
			},
		},
		{
			// Clojure and EDN comment with ; to the end of the line, and
			// their strings escape; names hold - and ?, so they are words of
			// their own, as when-let is.
			name:         "Clojure",
			extensions:   []string{".clj", ".cljs", ".cljc", ".edn"},
			interpreters: []string{"clojure", "bb"},
			aliases:      []string{"clj", "cljs", "clojure", "edn"},
			lineComment:  ";",
			rules: editor.LexerRules{
				LineComments: []string{";"},
				Strings:      []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "as-> binding case catch cond cond-> condp def defmacro defmethod defmulti defn defonce defprotocol defrecord deftype do doseq dotimes doto fn for if if-let if-not import in-ns let letfn loop ns quote recur require set! some-> throw try use var when when-let when-not while with-open",
					editor.TokenConstant, "true false nil",
				),
				IdentChars: "-?!*",
				Calls:      true,
				Operators:  "+-*/=<>!&|^~%:'#@.",
			},
		},
		{
			// Common Lisp, Scheme, Racket and Emacs Lisp comment with ; to the
			// end of the line and with #| ||, which nests; a name holds -.
			name:         "Lisp",
			extensions:   []string{".lisp", ".lsp", ".cl", ".el", ".scm", ".ss", ".rkt"},
			interpreters: []string{"sbcl", "ccl", "clisp", "racket", "guile", "emacs"},
			aliases:      []string{"lisp", "scheme", "common-lisp", "racket", "emacs-lisp", "elisp"},
			lineComment:  ";",
			blockComment: [2]string{"#|", "|#"},
			rules: editor.LexerRules{
				LineComments:  []string{";"},
				BlockComments: [][2]string{{"#|", "|#"}},
				NestComments:  true,
				Strings:       []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "apply begin car cdr cond cons defclass defconstant defgeneric defmacro defmethod defparameter defstruct defun defvar dolist dotimes else end funcall if lambda let let* letrec loop mapcar progn prog1 provide quote require setf setq unless when",
				),
				IdentChars: "-+*/?!",
				Operators:  "+-*/=<>!&|^~%:#'@",
			},
		},
		{
			// Julia comments from # to the end of the line and with #= =#,
			// which nests; a string may cross lines with three quotes.
			name:         "Julia",
			extensions:   []string{".jl"},
			interpreters: []string{"julia"},
			aliases:      []string{"jl"},
			lineComment:  "#",
			blockComment: [2]string{"#=", "=#"},
			tabSize:      4,
			rules: editor.LexerRules{
				LineComments:  []string{"#"},
				BlockComments: [][2]string{{"#=", "=#"}},
				NestComments:  true,
				Strings: []editor.StringRule{
					{Open: "\"\"\"", Close: "\"\"\"", Escape: '\\', Multiline: true},
					{Open: "\"", Close: "\"", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "abstract baremodule begin break catch const continue do else elseif end export finally for function global if import in isa let local macro module mutable primitive quote return struct try type using where while",
					editor.TokenType, "Any Bool Char Complex Float32 Float64 Int Int8 Int16 Int32 Int64 Nothing Number Real String Symbol UInt UInt8 UInt16 UInt32 UInt64 Vector Dict Array",
					editor.TokenConstant, "true false nothing",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators + "'$%",
			},
		},
		{
			// Perl comments from # to the end of the line; its strings escape
			// and its variables are $name.
			name:         "Perl",
			extensions:   []string{".pl", ".pm", ".perl"},
			interpreters: []string{"perl"},
			aliases:      []string{"pl", "perl5"},
			lineComment:  "#",
			tabSize:      4,
			rules: editor.LexerRules{
				LineComments: []string{"#"},
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '\\', Variables: true},
					{Open: "'", Close: "'", Escape: '\\'},
					{Open: "`", Close: "`", Escape: '\\', Multiline: true},
				},
				Words: moreWords(
					editor.TokenKeyword, "BEGIN END continue do else elsif eval for foreach given if last local my next no our package print printf redo require return say sub unless until use when while",
					editor.TokenConstant, "__FILE__ __LINE__ __PACKAGE__ undef",
				),
				Variables: true,
				Calls:     true,
				Operators: "+-*/%=<>!&|^~?:$@#%.",
			},
		},
		{
			// PowerShell comments from # to the end of the line and with <# #>;
			// its strings quote with ' or ", and a backtick escapes.
			name:         "PowerShell",
			extensions:   []string{".ps1", ".psm1", ".psd1"},
			interpreters: []string{"pwsh", "powershell"},
			aliases:      []string{"ps1", "ps", "pwsh"},
			lineComment:  "#",
			blockComment: [2]string{"<#", "#>"},
			tabSize:      4,
			rules: editor.LexerRules{
				LineComments:  []string{"#"},
				BlockComments: [][2]string{{"<#", "#>"}},
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '`', Variables: true},
					{Open: "'", Close: "'", Escape: 0},
				},
				Words: moreWords(
					editor.TokenKeyword, "begin break catch class continue data do dynamicparam else elseif end enum exit filter finally for foreach from function hidden if in param process return static switch throw trap try until using var while workflow",
					editor.TokenConstant, "true false null",
				),
				FoldCase:   true,
				Variables:  true,
				IdentChars: "-.",
				Calls:      true,
				Operators:  moreOperators + "$@.,",
			},
		},
		{
			// Batch comments with REM, whatever its case, and with :: where a
			// command may start: the editor's lexer rules would take the REM
			// of echo REMOVE for a comment, so the language tokenizes its
			// lines itself.
			name:        "Batch",
			extensions:  []string{".bat", ".cmd"},
			aliases:     []string{"bat", "batch", "cmd"},
			lineComment: "REM",
			tabSize:     4,
			tokenize:    tokenizeBatchLine,
		},
		{
			// Groovy's comments and strings are Java's; a name holds - in
			// Gradle's tasks, and .gradle files and Jenkinsfiles are Groovy.
			name:         "Groovy",
			extensions:   []string{".groovy", ".gradle", ".gvy"},
			filenames:    []string{"Jenkinsfile"},
			aliases:      []string{"groovy", "gradle"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			tabSize:      4,
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				Strings: []editor.StringRule{
					{Open: "\"\"\"", Close: "\"\"\"", Escape: '\\', Multiline: true},
					{Open: "'''", Close: "'''", Escape: '\\', Multiline: true},
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "abstract apply as assert break case catch class const continue def default dependencies do else enum extends final finally for goto if implements import in instanceof interface native new package plugins private protected public repositories return static strictfp super switch synchronized this throw throws trait transient try var void volatile while",
					editor.TokenConstant, "true false null",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators,
			},
		},
		{
			// CMake comments from # to the end of the line and with #[[ ]];
			// its commands are words before ( and their names ignore case.
			name:         "CMake",
			extensions:   []string{".cmake"},
			filenames:    []string{"CMakeLists.txt"},
			aliases:      []string{"cmake"},
			lineComment:  "#",
			blockComment: [2]string{"#[[", "]]"},
			rules: editor.LexerRules{
				LineComments:  []string{"#"},
				BlockComments: [][2]string{{"#[[", "]]"}},
				Strings:       []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}, {Open: "`", Close: "`", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "add_compile_definitions add_compile_options add_custom_command add_custom_target add_dependencies add_executable add_library add_subdirectory add_test cmake_host_system_information cmake_minimum_required cmake_parse_arguments configure_file else elseif endforeach endfunction endif endmacro endwhile file find_library find_package find_program foreach function if include install list macro math message option project return set string target_compile_definitions target_compile_options target_include_directories target_link_libraries unset while",
					editor.TokenConstant, "AND FALSE NOT OFF ON OR TRUE YES NO",
				),
				FoldCase:  true,
				Variables: true,
				Calls:     true,
				Operators: "+-*/%=<>!&|^:.$",
			},
		},
		{
			// LaTeX comments from % to the end of a line, where % after a
			// backslash is the character itself, and its commands are a
			// backslash and their names: no word rule can name them.
			name:        "LaTeX",
			extensions:  []string{".tex", ".sty", ".cls", ".ltx"},
			aliases:     []string{"tex", "latex"},
			lineComment: "%",
			tabSize:     4,
			tokenize:    tokenizeLaTeXLine,
		},
		{
			// V comments with // and with /* */, which nests, and quotes
			// strings with both quotes; its files are .vsh, and a .v file
			// reads as V by its text: the table gives .v to Verilog.
			name:         vLanguageName,
			extensions:   []string{".vsh"},
			aliases:      []string{"v", "vlang", "vsh"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				NestComments:  true,
				Strings: []editor.StringRule{
					{Open: "r'", Close: "'", Escape: 0},
					{Open: "'", Close: "'", Escape: '\\'},
					{Open: "\"", Close: "\"", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "as assert atomic break const continue defer else enum fn for go if import in interface is lock match module mut none or pub return rlock shared spawn struct type typeof unsafe",
					editor.TokenConstant, "true false none nil",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators + "$.",
			},
		},
		{
			// Solidity's comments and strings are C's; a doc comment is ///.
			name:         "Solidity",
			extensions:   []string{".sol"},
			aliases:      []string{"sol"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			tabSize:      4,
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "abstract anonymous as assembly break calldata catch constant constructor continue contract delete do else emit enum error event external fallback for function if immutable import indexed interface internal is library mapping memory modifier new override payable pragma private public pure receive return returns revert storage struct try unchecked using view virtual while",
					editor.TokenType, "address bool byte bytes bytes32 int int256 string uint uint8 uint16 uint32 uint64 uint256",
					editor.TokenConstant, "true false block msg now this tx",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators,
			},
		},
		{
			// Nim comments from # to the end of the line and with #[ ]#,
			// which nests; r"..." is a raw string and """ holds lines.
			name:         "Nim",
			extensions:   []string{".nim", ".nims", ".nimble"},
			aliases:      []string{"nim"},
			lineComment:  "#",
			blockComment: [2]string{"#[", "]#"},
			rules: editor.LexerRules{
				LineComments:  []string{"#"},
				BlockComments: [][2]string{{"#[", "]#"}},
				NestComments:  true,
				Strings: []editor.StringRule{
					{Open: "\"\"\"", Close: "\"\"\"", Multiline: true},
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "\"", Close: "\"", Prefix: "r", Escape: 0},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "addr and as asm bind block break case cast concept const continue converter defer discard distinct div do elif else end enum except export finally for from func generic if import in include interface is isnot iterator let macro method mixin mod not notin object of or out proc ptr raise ref return shl shr static template try tuple type using var when while xor yield",
					editor.TokenConstant, "true false nil",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators + ".",
			},
		},
		{
			// Crystal comments from # to the end of the line; a string
			// interpolates #{...} and a name may end in ? or !.
			name:        "Crystal",
			extensions:  []string{".cr"},
			aliases:     []string{"cr", "crystal"},
			lineComment: "#",
			rules: editor.LexerRules{
				LineComments: []string{"#"},
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '\\', InterpolationOpen: "#{", InterpolationClose: "}"},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "abstract alias as asm begin break case class def do else elsif end ensure enum extend for fun if in include instance_sizeof lib macro module next of out pointerof private protected require rescue return select self sizeof struct super then typeof uninitialized union unless until verbatim when while with yield",
					editor.TokenConstant, "true false nil",
				),
				IdentChars:   "?!",
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators,
			},
		},
		{
			// Odin comments with // and with /* */, which nests; its strings
			// escape, a backtick holds one raw and ' is a rune.
			name:         "Odin",
			extensions:   []string{".odin"},
			aliases:      []string{"odin"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				NestComments:  true,
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "`", Close: "`", Escape: 0},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "as auto_cast bit_field bit_set break case cast continue defer distinct do dynamic else enum fallthrough for foreign if import in matrix map not_in or_else or_return package proc range return struct switch transmute union using when",
					editor.TokenType, "any bool f32 f64 i8 i16 i32 i64 int rawptr rune string u8 u16 u32 u64 uint",
					editor.TokenConstant, "true false nil",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators,
			},
		},
		{
			// Gleam comments with // and its strings escape; its types are
			// capitalized.
			name:        "Gleam",
			extensions:  []string{".gleam"},
			aliases:     []string{"gleam"},
			lineComment: "//",
			rules: editor.LexerRules{
				LineComments: []string{"//"},
				Strings:      []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "as assert case const fn if import let opaque panic pub todo type use",
					editor.TokenConstant, "True False Nil",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators,
			},
		},
		{
			// Elm comments with -- and with {- -}, which nests.
			name:         "Elm",
			extensions:   []string{".elm"},
			aliases:      []string{"elm"},
			lineComment:  "--",
			blockComment: [2]string{"{-", "-}"},
			rules: editor.LexerRules{
				LineComments:  []string{"--"},
				BlockComments: [][2]string{{"{-", "-}"}},
				NestComments:  true,
				Strings: []editor.StringRule{
					{Open: "\"\"\"", Close: "\"\"\"", Multiline: true},
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "alias as case else exposing if import in infix let module of port then type where",
					editor.TokenConstant, "True False Nothing Just",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators,
			},
		},
		{
			// D comments with //, with /* */ and with /+ +/, which nests; its
			// strings escape, a backtick holds a raw string over lines and
			// r"..." is raw too.
			name:         "D",
			extensions:   []string{".d"},
			aliases:      []string{"d"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}, {"/+", "+/"}},
				NestComments:  true,
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "`", Close: "`", Multiline: true, Escape: 0},
					{Open: "'", Close: "'", Escape: '\\'},
					{Open: "\"", Close: "\"", Prefix: "r", Escape: 0},
				},
				Words: moreWords(
					editor.TokenKeyword, "abstract alias align asm assert auto break case cast catch class const continue debug default delegate delete deprecated do else enum export extern final finally for foreach foreach_reverse function goto if immutable import in inout interface invariant is lazy macro mixin module new nothrow out override package pragma private protected public pure ref return scope shared static struct super switch synchronized template this throw try typeid typeof union unittest version while with",
					editor.TokenType, "bool byte char dchar double float int long real short ubyte uint ulong ushort void wchar string",
					editor.TokenConstant, "true false null",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators + "$",
			},
		},
		{
			// Fortran comments from ! to the end of the line; its strings are
			// quoted with either quote and the quotes double inside, and its
			// words ignore case.
			name:        "Fortran",
			extensions:  []string{".f", ".for", ".f90", ".f95", ".f03", ".f08"},
			aliases:     []string{"fortran", "f90", "for"},
			lineComment: "!",
			rules: editor.LexerRules{
				LineComments: []string{"!"},
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: 0},
					{Open: "'", Close: "'", Escape: 0},
				},
				Words: moreWords(
					editor.TokenKeyword, "allocatable call case close common contains continue cycle data deallocate dimension do elemental else elseif end enddo endif entry equivalence exit external format function goto if implicit in inout intent interface module none only open operator out parameter pointer precision print private program public pure read real recursive result return rewind save select stop subroutine target then type use where while write",
					editor.TokenType, "character complex double integer logical",
					editor.TokenConstant, "false true",
				),
				FoldCase:  true,
				Calls:     true,
				Operators: "+-*/=<>!&|^~",
			},
		},
		{
			// Pascal comments with //, with { } and with (* *); its strings
			// quote with ' and its words ignore case.
			name:         "Pascal",
			extensions:   []string{".pas", ".pp", ".dpr", ".lpr"},
			aliases:      []string{"pas", "pascal", "delphi"},
			lineComment:  "//",
			blockComment: [2]string{"{", "}"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"{", "}"}, {"(*", "*)"}},
				Strings:       []editor.StringRule{{Open: "'", Close: "'", Escape: 0}},
				Words: moreWords(
					editor.TokenKeyword, "and array as asm begin case class const constructor destructor dispinterface div do downto else end except exports file finalization finally for function goto if implementation in inherited initialization inline interface is label library mod nil not object of or packed procedure program property raise record repeat resourcestring set shl shr string then threadvar to try type unit until uses var while with xor",
					editor.TokenConstant, "false true",
				),
				FoldCase:     true,
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators + ".@$",
			},
		},
		{
			// Ada comments from -- to the end of the line; its strings quote
			// with " and its words ignore case.
			name:        "Ada",
			extensions:  []string{".adb", ".ads"},
			aliases:     []string{"ada"},
			lineComment: "--",
			rules: editor.LexerRules{
				LineComments: []string{"--"},
				Strings:      []editor.StringRule{{Open: "\"", Close: "\"", Escape: 0}},
				Words: moreWords(
					editor.TokenKeyword, "abort abs abstract accept access aliased all and array at begin body case constant declare delay delta digits do else elsif end entry exception exit for function generic goto if in interface is limited loop mod new not null of or others out overriding package pragma private procedure protected raise range record rem renames requeue return reverse select separate some subtype synchronized tagged task terminate then type until use when while with xor",
					editor.TokenConstant, "false true",
				),
				FoldCase:     true,
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators + ".|",
			},
		},
		{
			// Assembly comments with ; to the end of the line, as the
			// assemblers of the x86, ARM and RISC-V targets do; # is no
			// comment because ARM and RISC-V write immediates with it.
			name:        "Assembly",
			extensions:  []string{".s", ".asm", ".nasm"},
			aliases:     []string{"asm", "assembly", "nasm"},
			lineComment: ";",
			rules: editor.LexerRules{
				LineComments: []string{";", "//"},
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "adc add and b call cbw cdq cmp cmov dec div idiv imul inc int j ja jae jb jbe je jg jge jl jle jmp jna jnb jne jnz jz lea loop mov movsx movzx mul nop not or pop push ret rol ror sal sar sbb shl shr sub syscall test xor",
				),
				FoldCase:  true,
				Operators: moreOperators + "$%@",
			},
		},
		{
			// GLSL comments with // and /* */, and its #version and #define
			// are preprocessor lines.
			name:         "GLSL",
			extensions:   []string{".glsl", ".vert", ".frag", ".geom", ".tesc", ".tese", ".comp"},
			aliases:      []string{"glsl"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				Strings:       []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "attribute break case const continue default discard do else for if in inout invariant layout out precision return struct switch uniform while",
					editor.TokenType, "bool bvec2 bvec3 bvec4 dmat2 dmat3 dmat4 double float ivec2 ivec3 ivec4 mat2 mat3 mat4 sampler2D samplerCube uint uvec2 uvec3 uvec4 vec2 vec3 vec4 void",
					editor.TokenConstant, "false true gl_FragColor gl_Position gl_VertexID",
				),
				Directives: true,
				Calls:      true,
				Operators:  moreOperators,
			},
		},
		{
			// HLSL is GLSL's C-like sibling: // and /* */ comments, and # for
			// its preprocessor.
			name:         "HLSL",
			extensions:   []string{".hlsl", ".hlsli", ".fx", ".fxh"},
			aliases:      []string{"hlsl"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				Strings:       []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "break case cbuffer class continue default discard do else for if in inout out return register sampler state switch struct technique technique10 technique11 typedef uniform unroll while",
					editor.TokenType, "bool double float half int matrix min16float sampler2D string uint vector void",
					editor.TokenConstant, "false true NULL",
				),
				Directives: true,
				Calls:      true,
				Operators:  moreOperators,
			},
		},
		{
			// WGSL comments with // and with /* */, which nests, and writes
			// its attributes as @name.
			name:         "WGSL",
			extensions:   []string{".wgsl"},
			aliases:      []string{"wgsl"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				NestComments:  true,
				Words: moreWords(
					editor.TokenKeyword, "break case const continue continuing default diagnostic else enable fn for if let loop override return struct switch var while",
					editor.TokenType, "array atomic bool f16 f32 i32 mat2x2 mat2x3 mat2x4 mat3x2 mat3x3 mat3x4 mat4x2 mat4x3 mat4x4 ptr sampler texture_2d u32 vec2f vec2i vec2u vec3f vec3i vec3u vec4f vec4i vec4u",
					editor.TokenConstant, "false true",
				),
				Decorator: '@',
				Calls:     true,
				Operators: moreOperators,
			},
		},
		{
			// Metal is C++'s subset: // and /* */ comments, # preprocessor
			// lines and its address qualifiers.
			name:         "Metal",
			extensions:   []string{".metal"},
			aliases:      []string{"metal"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				Strings:       []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "break case const continue default do else enum for if inline kernel namespace return sizeof static struct switch template typedef typename union using vertex while",
					editor.TokenType, "bool char float half int long metal::matrix metal::texture2d metal::vec short uchar uint ulong ushort void",
					editor.TokenConstant, "false true nil",
				),
				Directives: true,
				Calls:      true,
				Operators:  moreOperators,
			},
		},
		{
			// Prisma comments with // and writes its blocks as model, enum,
			// generator and datasource.
			name:        "Prisma",
			extensions:  []string{".prisma"},
			aliases:     []string{"prisma"},
			lineComment: "//",
			rules: editor.LexerRules{
				LineComments: []string{"//"},
				Strings:      []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "datasource enum generator model type view",
					editor.TokenConstant, "false true",
				),
				AssignKeys:   true,
				CapitalTypes: true,
				Calls:        true,
				Operators:    "=<>!+-*/?@:[]",
			},
		},
		{
			// Starlark is Python's subset: # comments, triple-quoted strings
			// over lines and its BUILD and WORKSPACE files.
			name:        "Starlark",
			extensions:  []string{".bzl", ".star"},
			filenames:   []string{"BUILD", "BUILD.bazel", "WORKSPACE", "WORKSPACE.bazel", "BUCK", "Tiltfile"},
			aliases:     []string{"starlark", "bazel", "bzl"},
			lineComment: "#",
			rules: editor.LexerRules{
				LineComments: []string{"#"},
				Strings: []editor.StringRule{
					{Open: "\"\"\"", Close: "\"\"\"", Escape: '\\', Multiline: true},
					{Open: "'''", Close: "'''", Escape: '\\', Multiline: true},
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "and break continue def elif else for if in lambda load pass return while yield",
					editor.TokenConstant, "False None True",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators,
			},
		},
		{
			// Just files comment from # to the end of the line, hold their
			// recipes' names with - and ? in them, and quote both ways.
			name:        "Just",
			extensions:  []string{".just"},
			filenames:   []string{"justfile", ".justfile", "Justfile", "justfile.work"},
			aliases:     []string{"just", "justfile"},
			lineComment: "#",
			rules: editor.LexerRules{
				LineComments: []string{"#"},
				Strings: []editor.StringRule{
					{Open: "\"\"\"", Close: "\"\"\"", Escape: '\\', Multiline: true},
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: 0},
				},
				Words: moreWords(
					editor.TokenKeyword, "alias export import mod set unexport",
					editor.TokenConstant, "true false",
				),
				IdentChars: "-",
				Calls:      true,
				Operators:  moreOperators + "$@",
			},
		},
		{
			// Nushell comments from # to the end of the line, quotes raw with
			// a backtick, and keeps - inside its command names.
			name:         "Nushell",
			extensions:   []string{".nu"},
			interpreters: []string{"nu"},
			aliases:      []string{"nu", "nushell"},
			lineComment:  "#",
			rules: editor.LexerRules{
				LineComments: []string{"#"},
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '\\', Variables: true},
					{Open: "'", Close: "'", Escape: 0},
					{Open: "`", Close: "`", Escape: 0},
				},
				Words: moreWords(
					editor.TokenKeyword, "alias break const continue def def-env else export for if in let loop match module mut return try use while",
					editor.TokenConstant, "false null true",
				),
				IdentChars: "-",
				Calls:      true,
				Operators:  moreOperators + "$.",
			},
		},
		{
			// CUE comments with // and /* */, and its definitions and hidden
			// fields start with #, _ and $, which are part of their names.
			name:         "CUE",
			extensions:   []string{".cue"},
			aliases:      []string{"cue", "cuelang"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				Strings: []editor.StringRule{
					{Open: "\"\"\"", Close: "\"\"\"", Escape: '\\', Multiline: true},
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "for if import in let package",
					editor.TokenConstant, "false null true",
				),
				IdentChars: "-_#$",
				Calls:      true,
				Operators:  moreOperators + ".*&|",
			},
		},
		{
			// Verilog and SystemVerilog comment with // and /* */; the .v
			// files a V program has are given to V by their text.
			name:         verilogLanguageName,
			extensions:   []string{".v", ".vh", ".sv", ".svh"},
			aliases:      []string{"verilog", "sv", "systemverilog"},
			lineComment:  "//",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				Strings:       []editor.StringRule{{Open: "\"", Close: "\"", Escape: '\\'}},
				Words: moreWords(
					editor.TokenKeyword, "always always_comb always_ff always_latch assert assign assume automatic begin case casex casez class cover default defparam else endcase endclass endfunction endgenerate endinterface endmodule endpackage endprimitive endproperty endsequence endspecify endtable endtask enum for forever function generate if import initial inout input interface localparam logic module negedge or output package parameter posedge primitive property reg repeat sequence specify struct table task typedef while wire",
					editor.TokenConstant, "false true",
				),
				Calls:     true,
				Operators: moreOperators + "@#",
			},
		},
		{
			// VHDL comments from -- to the end of the line, quotes with " and
			// ignores case, as Ada does.
			name:         "VHDL",
			extensions:   []string{".vhd", ".vhdl"},
			aliases:      []string{"vhdl"},
			lineComment:  "--",
			blockComment: [2]string{"/*", "*/"},
			rules: editor.LexerRules{
				LineComments:  []string{"--"},
				BlockComments: [][2]string{{"/*", "*/"}},
				Strings:       []editor.StringRule{{Open: "\"", Close: "\"", Escape: 0}},
				Words: moreWords(
					editor.TokenKeyword, "after alias architecture array assert attribute begin block body buffer bus case component configuration constant disconnect downto else elsif end entity exit file for function generate generic group guarded if impure in inertial inout is label library linkage literal loop map mod nand new next nor not null of on open or others out package port postponed procedure process pure range record register reject rem report return rol ror select severity shared signal sla sll sra srl subtype then to transport type unaffected units until use variable wait when while with xnor xor",
					editor.TokenType, "bit bit_vector boolean integer natural positive signed std_logic std_logic_vector string unsigned",
					editor.TokenConstant, "false true",
				),
				FoldCase:  true,
				Calls:     true,
				Operators: moreOperators + "&",
			},
		},
		{
			// go.mod and go.work comment with // and are not Go: their
			// directives are words of their own.
			name:        "Go Module",
			filenames:   []string{"go.mod", "go.work"},
			aliases:     []string{"gomod", "go.mod", "gomodfile"},
			lineComment: "//",
			tabSize:     4,
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"/*", "*/"}},
				Strings: []editor.StringRule{
					{Open: "`", Close: "`", Multiline: true, Escape: 0},
					{Open: "\"", Close: "\"", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "exclude go godebug ignore indirect local module replace require retract tool toolchain use",
				),
				Operators: moreOperators + ".",
			},
		},
		{
			// The files that say what to leave out of a build comment from #
			// to the end of the line, and negate a pattern with !.
			name:        "Ignore",
			filenames:   []string{".gitignore", ".dockerignore", ".npmignore", ".eslintignore", ".prettierignore", ".rgignore", ".hgignore", ".bazelignore", ".gcloudignore", ".vercelignore"},
			aliases:     []string{"gitignore", "ignore", "dockerignore"},
			lineComment: "#",
			rules: editor.LexerRules{
				LineComments: []string{"#"},
				Operators:    "!*+",
			},
		},
		{
			// .env files comment from # to the end of the line and write
			// their keys before an =: the key is a property of its own.
			name:        "Dotenv",
			extensions:  []string{".env"},
			filenames:   []string{".env", ".env.example", ".env.sample", ".env.template", ".env.defaults", ".env.local", ".env.development", ".env.production", ".env.test"},
			aliases:     []string{"dotenv", "env"},
			lineComment: "#",
			rules: editor.LexerRules{
				LineComments: []string{"#"},
				Strings: []editor.StringRule{
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: 0},
				},
				Words:      moreWords(editor.TokenKeyword, "export unset"),
				AssignKeys: true,
				Variables:  true,
				Operators:  moreOperators + "$\"",
			},
		},
		{
			// A Minecraft function comments from # to the end of the line,
			// runs its commands by name and picks its targets with @.
			name:        "Minecraft Function",
			extensions:  []string{".mcfunction"},
			aliases:     []string{"mcfunction", "minecraft"},
			lineComment: "#",
			rules: editor.LexerRules{
				LineComments: []string{"#"},
				Words: moreWords(
					editor.TokenKeyword, "advancement attribute bossbar clear clone data difficulty effect enchant execute experience fill forceload function gamemode gamerule give item kill locate loot particle place playsound recipe reload replaceitem return ride run save-all say schedule scoreboard seed setblock setworldspawn spawnpoint spreadplayers stop summon tag team tellraw testfor testforblock tick time title tp trigger weather xp",
					editor.TokenConstant, "false true",
				),
				Decorator: '@',
				Operators: "~^:=+-*/.",
			},
		},
		{
			// An Astro file is TypeScript between --- fences and markup
			// outside: the editor's markup highlighter is MyGo's own, so the
			// table reads the whole file as scripts and comments, which shows
			// the frontmatter of the components it is written in.
			name:        "Astro",
			extensions:  []string{".astro"},
			aliases:     []string{"astro"},
			lineComment: "//",
			rules: editor.LexerRules{
				LineComments:  []string{"//"},
				BlockComments: [][2]string{{"<!--", "-->"}, {"/*", "*/"}},
				Strings: []editor.StringRule{
					{Open: "`", Close: "`", Escape: '\\', Multiline: true},
					{Open: "\"", Close: "\"", Escape: '\\'},
					{Open: "'", Close: "'", Escape: '\\'},
				},
				Words: moreWords(
					editor.TokenKeyword, "as async await case catch class const default else export for from function if import in interface let new of props return switch type typeof while",
					editor.TokenConstant, "false null true undefined",
				),
				CapitalTypes: true,
				Calls:        true,
				Operators:    moreOperators,
			},
		},
	}
}

// batchKeywords are the words a batch command opens with, in lower case.
var batchKeywords = map[string]bool{
	"call": true, "cd": true, "chdir": true, "cls": true, "copy": true, "date": true,
	"del": true, "dir": true, "do": true, "echo": true, "else": true, "endlocal": true,
	"erase": true, "errorlevel": true, "exist": true, "exit": true, "for": true,
	"goto": true, "if": true, "in": true, "md": true, "mkdir": true, "move": true,
	"not": true, "path": true, "pause": true, "popd": true, "pushd": true,
	"rd": true, "ren": true, "rename": true, "rmdir": true, "set": true,
	"setlocal": true, "shift": true, "start": true, "time": true, "title": true,
	"type": true, "ver": true, "vol": true,
}

// tokenizeBatchLine tokenizes one line of a batch file, which the editor's
// lexer rules can't describe: REM is a comment only where a command may
// start and whatever its case, :: is a comment too, a string spans a line
// without escapes, and %name%, %1 and %%i are variables.
func tokenizeBatchLine(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	t := moreTokens{line: line, tokens: tokens}
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if batchCommentAt(line, i) {
		t.fill(i)
		t.add(len(line), editor.TokenComment)
		return t.tokens, 0
	}
	for i < len(line) {
		c := line[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c == '"':
			j := i + 1
			for j < len(line) && line[j] != '"' {
				j++
			}
			if j < len(line) {
				j++
			}
			t.fill(i)
			t.add(j, editor.TokenString)
			i = j
		case c == '%':
			j := i + 1
			for j < len(line) && (isBatchWordByte(line[j]) || line[j] == '%') {
				j++
			}
			t.fill(i)
			t.add(j, editor.TokenVariable)
			i = j
		case c == '@' || c == '(' || c == ')' || c == '=' || c == ',' || c == ';' || c == ':':
			t.fill(i)
			t.add(i+1, editor.TokenPunctuation)
			i++
		case c == '-' || c == '/' || c == '^' || c == '&' || c == '|' || c == '<' || c == '>':
			t.fill(i)
			t.add(i+1, editor.TokenOperator)
			i++
		case isBatchWordByte(c):
			j := i + 1
			for j < len(line) && isBatchWordByte(line[j]) {
				j++
			}
			kind := editor.TokenVariable
			if batchKeywords[strings.ToLower(line[i:j])] {
				kind = editor.TokenKeyword
			}
			t.fill(i)
			t.add(j, kind)
			i = j
		default:
			i++
		}
	}
	t.plain()
	return t.tokens, 0
}

// batchCommentAt reports whether a comment opens at i, where a command may
// start: REM, in any case and on its own, or ::.
func batchCommentAt(line string, i int) bool {
	rest := strings.ToLower(line[i:])
	if strings.HasPrefix(rest, "::") {
		return true
	}
	rest = strings.TrimPrefix(rest, "@")
	if !strings.HasPrefix(rest, "rem") {
		return false
	}
	rest = rest[len("rem"):]
	return rest == "" || strings.IndexByte(" \t:/.,;+@", rest[0]) >= 0
}

// isBatchWordByte reports whether c may stand in a batch name or a number.
func isBatchWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// tokenizeLaTeXLine tokenizes one line of LaTeX: % comments to the end of the
// line, where a % after a backslash is the character itself, and a backslash
// and the letters after it are the command the line runs, which no word rule
// can name.
func tokenizeLaTeXLine(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	t := moreTokens{line: line, tokens: tokens}
	for i := 0; i < len(line); {
		c := line[i]
		switch {
		case c == '%':
			t.fill(i)
			t.add(len(line), editor.TokenComment)
			return t.tokens, 0
		case c == '\\':
			j := i + 1
			if j < len(line) && isLaTeXCommandByte(line[j]) {
				for j < len(line) && isLaTeXCommandByte(line[j]) {
					j++
				}
			} else if j < len(line) {
				j++
			}
			t.fill(i)
			t.add(j, editor.TokenKeyword)
			i = j
		case c == '{' || c == '}' || c == '[' || c == ']' || c == '&':
			t.fill(i)
			t.add(i+1, editor.TokenPunctuation)
			i++
		case c == '^' || c == '_' || c == '$' || c == '~':
			t.fill(i)
			t.add(i+1, editor.TokenOperator)
			i++
		default:
			i++
		}
	}
	t.plain()
	return t.tokens, 0
}

// isLaTeXCommandByte reports whether c may stand in a command's name.
func isLaTeXCommandByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '@'
}

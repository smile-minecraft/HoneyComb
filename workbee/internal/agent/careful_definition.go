package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// testDefinitions maps every file that defines a test to a digest of the part
// that defines it. A proof belongs to the definitions it was made with.
type testDefinitions map[string]string

var (
	testArguments = regexp.MustCompile(`(?:\[[^\]]*\]|\([^()]*\))+$`)
	// distinctiveName is a name nobody gives to anything but a test, so any file
	// that holds it has to do with the test.
	distinctiveName = regexp.MustCompile(`^(?:Test|Fuzz|Benchmark|Example|test)[A-Za-z0-9_]{3,}$`)
	goTestName      = regexp.MustCompile(`^(?:Test|Fuzz|Benchmark|Example)\w*(?:/|$)`)
)

// testWord is the part of a printed test name that the source has to hold: the
// function, or the title without the groups around it and its arguments. It is
// empty when the name is too short to look for.
func testWord(name string) string {
	if goTestName.MatchString(name) {
		name, _, _ = strings.Cut(name, "/")
	} else {
		name = strings.TrimSpace(testArguments.ReplaceAllString(name, ""))
		for _, separator := range []string{" > ", " \u203a ", "::"} {
			if at := strings.LastIndex(name, separator); at >= 0 {
				name = name[at+len(separator):]
			}
		}
		if !strings.ContainsAny(name, " \t") {
			name = name[strings.LastIndex(name, ".")+1:]
		}
	}
	if utf8.RuneCountInString(name) < 3 {
		return ""
	}
	return name
}

// testDefinition returns the digest of what one file says about the test, empty
// when the file does not define it.
//
// In Go it covers the test function alone, with the package level declarations
// it uses, so that adding another test or a helper to the file leaves the proof
// of the first one standing. Everywhere else it covers the whole file.
func testDefinition(file string, content []byte, name string) string {
	word := testWord(name)
	if word == "" {
		return ""
	}
	if strings.EqualFold(path.Ext(file), ".go") && goTestName.MatchString(name) {
		if parts, ok := goTestSource(content, strings.Split(name, "/")); ok {
			return digestOf(parts...)
		}
		// Code that does not parse is compared as a whole.
	}
	if !containsWord(string(content), word) {
		return ""
	}
	if !distinctiveName.MatchString(word) && !isTestPath(file) && !declaresTest(string(content), word) {
		return ""
	}
	return digestOf(string(content))
}

func digestOf(parts ...string) string {
	if len(parts) == 0 {
		return ""
	}
	digest := sha256.New()
	for _, part := range parts {
		_, _ = digest.Write([]byte(part))
		_, _ = digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// declaresTest looks for the usual ways to declare a test in a file that is not
// named like a test file. An ordinary name in product code is no declaration:
// the function that a test is named after would count as the test otherwise.
func declaresTest(content, word string) bool {
	quoted := regexp.QuoteMeta(word)
	return regexp.MustCompile(
		"\\b(?:test|it|specify|scenario)\\b[\\w.]*\\s*\\(\\s*[\"'`]" + quoted + "[\"'`]" +
			`|#\[(?:\w+::)*test\b[^\]]*\][^{}]*\bfn\s+` + quoted + `\b` +
			`|@(?:\w+)?Test\b[^{}]*\b(?:void|fun|func)\s+` + quoted + `\b`,
	).MatchString(content)
}

// containsWord reports whether content holds word and not only a longer name
// around it.
func containsWord(content, word string) bool {
	first, _ := utf8.DecodeRuneInString(word)
	last, _ := utf8.DecodeLastRuneInString(word)
	for from := 0; ; {
		at := strings.Index(content[from:], word)
		if at < 0 {
			return false
		}
		start, end := from+at, from+at+len(word)
		before, _ := utf8.DecodeLastRuneInString(content[:start])
		after, _ := utf8.DecodeRuneInString(content[end:])
		if !(nameRune(first) && nameRune(before)) && !(nameRune(last) && nameRune(after)) {
			return true
		}
		from = end
	}
}

func nameRune(r rune) bool {
	return r != utf8.RuneError && (r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r))
}

// goTestSource returns the source of the test function names[0], of suite
// methods named like one of its subtests, and of the package level constants,
// variables, types and imports they use. Functions they call are helpers and
// are left out. It reports false for code that does not parse.
func goTestSource(content []byte, names []string) ([]string, bool) {
	files := token.NewFileSet()
	parsed, err := parser.ParseFile(files, "", content, parser.SkipObjectResolution)
	if err != nil {
		return nil, false
	}
	base := files.File(parsed.FileStart)
	source := func(node ast.Node) string {
		return string(content[base.Offset(node.Pos()):base.Offset(node.End())])
	}
	var parts []string
	used := map[string]bool{}
	use := func(node ast.Node) {
		ast.Inspect(node, func(n ast.Node) bool {
			if name, ok := n.(*ast.Ident); ok {
				used[name.Name] = true
			}
			return true
		})
	}
	for _, declaration := range parsed.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if name := function.Name.Name; name == names[0] && function.Recv == nil || function.Recv != nil && slices.Contains(names[1:], name) {
			parts = append(parts, source(function))
			use(function)
		}
	}
	if len(parts) == 0 {
		return nil, true
	}
	taken := map[ast.Node]bool{}
	for again := true; again; {
		again = false
		for _, declaration := range parsed.Decls {
			group, ok := declaration.(*ast.GenDecl)
			if !ok || taken[group] {
				continue
			}
			for _, spec := range group.Specs {
				if taken[spec] || !slices.ContainsFunc(declaredNames(spec), func(name string) bool { return used[name] }) {
					continue
				}
				again = true
				if group.Tok == token.IMPORT {
					// Another import in the block says nothing about this test.
					taken[spec] = true
					parts = append(parts, source(spec))
					continue
				}
				taken[group] = true
				parts = append(parts, source(group))
				use(group)
				break
			}
		}
	}
	slices.Sort(parts)
	return parts, true
}

func declaredNames(spec ast.Spec) []string {
	switch spec := spec.(type) {
	case *ast.ImportSpec:
		if spec.Name != nil {
			return []string{spec.Name.Name}
		}
		return []string{path.Base(strings.Trim(spec.Path.Value, "`\""))}
	case *ast.TypeSpec:
		return []string{spec.Name.Name}
	case *ast.ValueSpec:
		var names []string
		for _, name := range spec.Names {
			names = append(names, name.Name)
		}
		return names
	}
	return nil
}

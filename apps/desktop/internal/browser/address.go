// Package browser holds the rules and the state of the Browser surface of
// HoneyComb Studio: which addresses its system web view may open, and what the
// panel shows while a page loads, fails or is refused.
//
// The rules here are pure: they read no file, no network and no window, so the
// panel and the tests of its states share one answer to "may this address
// open?".
package browser

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Reasons the Browser panel refuses an address. Every one of them is a
// sentence the panel shows as it is.
var (
	// ErrEmptyAddress is an empty address bar.
	ErrEmptyAddress = errors.New("Enter a web address")
	// ErrNotWebAddress is an address holding characters no address has.
	ErrNotWebAddress = errors.New("That is not a web address")
	// ErrSchemeNotAllowed is an address that is neither http, https nor
	// about:blank.
	ErrSchemeNotAllowed = errors.New("The browser panel opens only http and https addresses")
	// ErrNoHost is an http or https address that names no host.
	ErrNoHost = errors.New("The address names no host")
)

// Resolve turns what the user typed in the address bar into the address the
// panel loads. An address without a scheme gets http for localhost and for IP
// literals, and https for everything else.
func Resolve(raw string) (string, error) {
	address := strings.TrimSpace(raw)
	if address == "" {
		return "", ErrEmptyAddress
	}
	if !printable(address) {
		return "", ErrNotWebAddress
	}
	scheme, _, hasScheme := splitScheme(address)
	if !hasScheme {
		address = defaultSchemeFor(address) + "://" + address
		scheme, _, _ = splitScheme(address)
	}
	if scheme != "http" && scheme != "https" {
		return "", schemeRefusal(scheme, address)
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return "", ErrNoHost
	}
	// A host is not case sensitive, and browsers show it in lowercase.
	u.Host = strings.ToLower(u.Host)
	return u.String(), nil
}

// CheckTopLevel reports whether the panel lets a top-level navigation of its
// page go ahead. It is the rule for every address that reaches the page
// without the user typing it in the address bar: a link, a script's
// navigation, a redirect and the address a page committed to.
//
// Only http and https go through, and about:blank. Every other scheme, such as
// file:, javascript:, data: or one an app registers, is refused with a
// sentence that says so.
func CheckTopLevel(raw string) error {
	address := strings.TrimSpace(raw)
	if address == "" {
		return ErrEmptyAddress
	}
	if !printable(address) {
		return ErrNotWebAddress
	}
	if strings.EqualFold(address, "about:blank") {
		return nil
	}
	scheme, _, ok := splitScheme(address)
	if !ok {
		return fmt.Errorf("%w: this link has no scheme", ErrSchemeNotAllowed)
	}
	if scheme != "http" && scheme != "https" {
		return schemeRefusal(scheme, address)
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return ErrNoHost
	}
	return nil
}

// schemeRefusal names the scheme a refused address asked for.
func schemeRefusal(scheme, address string) error {
	if scheme == "" {
		return fmt.Errorf("%w: %s is not one", ErrSchemeNotAllowed, CleanText(address, 60))
	}
	return fmt.Errorf("%w: %s: is blocked", ErrSchemeNotAllowed, CleanText(scheme, 20))
}

// CleanText makes text that comes from a web page fit to show: one line, no
// control characters, at most max runes, ending in an ellipsis when it was
// cut. max of 0 keeps the whole text.
//
// A page's title and address are someone else's words: the panel shows them as
// text, never as markup, and this keeps them from carrying anything else.
func CleanText(text string, max int) string {
	var b strings.Builder
	space := false
	for _, r := range text {
		if unicode.Is(unicode.Bidi_Control, r) {
			// These reorder the text around them.
			continue
		}
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	clean := b.String()
	if max <= 0 || utf8.RuneCountInString(clean) <= max {
		return clean
	}
	runes := []rune(clean)
	return strings.TrimRight(string(runes[:max]), " ") + "..."
}

// Scheme returns the scheme an address was written with, lowercased, or "" when
// it has none. A host and port, as localhost:3000, has none.
func Scheme(input string) string {
	scheme, _, _ := splitScheme(strings.TrimSpace(input))
	return scheme
}

// LooksLikeHost reports whether input, an address without a scheme, names a
// host rather than a path of a project file: localhost, an IP literal, a host
// with a port, or a name with a dot in it. A path such as docs/guide.html is
// not one.
func LooksLikeHost(input string) bool {
	address := strings.TrimSpace(input)
	if address == "" || strings.ContainsAny(address, " \t\r\n") {
		return false
	}
	if _, _, ok := splitScheme(address); ok {
		return false
	}
	host := hostOf(address)
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host) != nil {
		return true
	}
	return strings.Contains(host, ".")
}

// defaultSchemeFor picks the scheme of an address that has none: http for
// localhost and IP literals, https for everything else.
func defaultSchemeFor(address string) string {
	host := hostOf(address)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host) != nil {
		return "http"
	}
	return "https"
}

// hostOf returns the host of an address that has no scheme.
func hostOf(address string) string {
	rest := address
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		rest = rest[i+1:]
	}
	if strings.HasPrefix(rest, "[") {
		if end := strings.Index(rest, "]"); end > 0 {
			return strings.ToLower(rest[1:end])
		}
		return strings.ToLower(rest)
	}
	if host, _, err := net.SplitHostPort(rest); err == nil {
		return strings.ToLower(host)
	}
	return strings.ToLower(rest)
}

// splitScheme splits the scheme off an address. A host and port, as
// localhost:3000 or example.com:8080, has no scheme, and neither has an
// address that starts with an IP literal in brackets.
func splitScheme(address string) (scheme, rest string, ok bool) {
	if strings.HasPrefix(address, "[") {
		return "", address, false
	}
	for i, r := range address {
		if r == ':' {
			candidate := address[:i]
			if !validScheme(candidate) {
				return "", address, false
			}
			after := address[i+1:]
			head, _, _ := strings.Cut(after, "/")
			if head != "" && allDigits(head) {
				return "", address, false
			}
			return strings.ToLower(candidate), after, true
		}
		if !schemeRune(r, i == 0) {
			return "", address, false
		}
	}
	return "", address, false
}

// validScheme reports whether text is a scheme: a letter, then letters,
// digits, +, - and .
func validScheme(text string) bool {
	if text == "" {
		return false
	}
	for i, r := range text {
		if !schemeRune(r, i == 0) {
			return false
		}
	}
	return true
}

// schemeRune reports whether r may stand at a position of a scheme.
func schemeRune(r rune, first bool) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		return true
	case first:
		return false
	case r >= '0' && r <= '9':
		return true
	case r == '+', r == '-', r == '.':
		return true
	}
	return false
}

// allDigits reports whether text is one or more digits.
func allDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// printable reports whether text holds no control character: a newline or a
// tab inside an address is how a scheme hides from a reader.
func printable(text string) bool {
	for _, r := range text {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

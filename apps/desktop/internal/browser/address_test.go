package browser

import (
	"errors"
	"strings"
	"testing"
)

func TestResolveAddsTheSchemeAnAddressHasNoneOf(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"example.com", "https://example.com"},
		{"example.com/docs", "https://example.com/docs"},
		{"EXAMPLE.COM", "https://example.com"},
		{"Example.Com", "https://example.com"},
		{"  example.com  ", "https://example.com"},
		{"localhost", "http://localhost"},
		{"localhost:3000", "http://localhost:3000"},
		{"localhost:3000/app?q=1", "http://localhost:3000/app?q=1"},
		{"app.localhost:8080", "http://app.localhost:8080"},
		{"127.0.0.1:5173", "http://127.0.0.1:5173"},
		{"192.168.1.20", "http://192.168.1.20"},
		{"[::1]:3000", "http://[::1]:3000"},
		{"http://example.com", "http://example.com"},
		{"https://example.com/a/b", "https://example.com/a/b"},
		{"  https://example.com  ", "https://example.com"},
		{"HTTPS://Example.com/Path", "https://example.com/Path"},
		{"http://localhost:3000", "http://localhost:3000"},
	} {
		got, err := Resolve(tc.in)
		if err != nil {
			t.Errorf("Resolve(%q) = error %v, want %q", tc.in, err, tc.want)
			continue
		}
		if got != tc.want {
			t.Errorf("Resolve(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveRefusesWhatIsNoWebAddress(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want error
	}{
		{"", ErrEmptyAddress},
		{"   ", ErrEmptyAddress},
		{"\t", ErrEmptyAddress},
		{"file:///etc/passwd", ErrSchemeNotAllowed},
		{"FILE:///etc/passwd", ErrSchemeNotAllowed},
		{"javascript:alert(1)", ErrSchemeNotAllowed},
		{"JaVaScRiPt:alert(1)", ErrSchemeNotAllowed},
		{"data:text/html,<h1>hi</h1>", ErrSchemeNotAllowed},
		{"about:blank", ErrSchemeNotAllowed},
		{"honeycomb://session/1", ErrSchemeNotAllowed},
		{"chrome://settings", ErrSchemeNotAllowed},
		{"mailto:someone@example.com", ErrSchemeNotAllowed},
		{"java\nscript:alert(1)", ErrNotWebAddress},
		{"http://exa\tmple.com", ErrNotWebAddress},
		{"http://", ErrNoHost},
		{"https:///path", ErrNoHost},
	} {
		got, err := Resolve(tc.in)
		if !errors.Is(err, tc.want) {
			t.Errorf("Resolve(%q) = %q, %v, want error %v", tc.in, got, err, tc.want)
		}
	}
}

func TestCheckTopLevelLetsWebPagesThrough(t *testing.T) {
	for _, address := range []string{
		"http://example.com",
		"https://example.com/",
		"https://example.com/a/b?c=d#e",
		"  https://example.com  ",
		"HTTPS://Example.com",
		"http://localhost:3000",
		"http://127.0.0.1:8080/redirected",
		"about:blank",
		"  about:blank  ",
		"ABOUT:BLANK",
	} {
		if err := CheckTopLevel(address); err != nil {
			t.Errorf("CheckTopLevel(%q) = %v, want nil", address, err)
		}
	}
}

func TestCheckTopLevelRefusesEveryOtherScheme(t *testing.T) {
	for _, tc := range []struct {
		address string
		want    error
	}{
		{"file:///etc/passwd", ErrSchemeNotAllowed},
		{"FILE:///etc/passwd", ErrSchemeNotAllowed},
		{"FiLe:///Users/someone/secret.txt", ErrSchemeNotAllowed},
		{"javascript:alert(1)", ErrSchemeNotAllowed},
		{"JavaScript:alert(1)", ErrSchemeNotAllowed},
		{"  javascript:alert(1)  ", ErrSchemeNotAllowed},
		{"data:text/html,<h1>hi</h1>", ErrSchemeNotAllowed},
		{"DATA:text/html;base64,PGgxPmhpPC9oMT4=", ErrSchemeNotAllowed},
		{"honeycomb://open", ErrSchemeNotAllowed},
		{"honeycomb-studio://x", ErrSchemeNotAllowed},
		{"chrome://settings", ErrSchemeNotAllowed},
		{"blob:https://example.com/1", ErrSchemeNotAllowed},
		{"about:srcdoc", ErrSchemeNotAllowed},
		{"mailto:someone@example.com", ErrSchemeNotAllowed},
		{"//example.com", ErrSchemeNotAllowed},
		{"example.com", ErrSchemeNotAllowed},
		{"java\tscript:alert(1)", ErrNotWebAddress},
		{"java\nscript:alert(1)", ErrNotWebAddress},
		{"https://exam\nple.com/", ErrNotWebAddress},
		{"", ErrEmptyAddress},
		{"http://", ErrNoHost},
		{"https://", ErrNoHost},
	} {
		if err := CheckTopLevel(tc.address); !errors.Is(err, tc.want) {
			t.Errorf("CheckTopLevel(%q) = %v, want error %v", tc.address, err, tc.want)
		}
	}
}

// TestCheckTopLevelRefusesRedirectsToLocalFiles is the rule a redirect to a
// file reaches: the address a page committed to goes through the same check.
func TestCheckTopLevelRefusesRedirectsToLocalFiles(t *testing.T) {
	for _, address := range []string{
		"file:///etc/passwd",
		"file:///Volumes/Data/project/.env",
		"javascript:fetch('file:///etc/passwd')",
		"data:text/html,<script>1</script>",
	} {
		if err := CheckTopLevel(address); err == nil {
			t.Errorf("CheckTopLevel(%q) = nil, want a refusal", address)
		}
	}
	for _, address := range []string{
		"https://example.com/after-the-redirect",
		"http://example.com/after-the-redirect",
	} {
		if err := CheckTopLevel(address); err != nil {
			t.Errorf("CheckTopLevel(%q) = %v, want nil", address, err)
		}
	}
}

// TestRefusalNamesTheScheme keeps the sentence a refusal shows short and
// readable, naming what was blocked and never echoing a whole page of it.
func TestRefusalNamesTheScheme(t *testing.T) {
	err := CheckTopLevel("javascript:alert(1)")
	if err == nil || !strings.Contains(err.Error(), "javascript: is blocked") {
		t.Fatalf("refusal = %v, want the blocked scheme named", err)
	}
	long := "data:text/html," + strings.Repeat("x", 4000)
	if got := CheckTopLevel(long).Error(); len(got) > 120 {
		t.Errorf("refusal of a long address = %d bytes, want it cut short", len(got))
	}
}

func TestCleanTextKeepsOneLineAndNoControlCharacters(t *testing.T) {
	for _, tc := range []struct {
		in   string
		max  int
		want string
	}{
		{"  Notes  ", 40, "Notes"},
		{"Notes\nand   more", 40, "Notes and more"},
		{"Notes\u0000\u0007", 40, "Notes"},
		{"  \n  ", 40, ""},
		{"abcdefghij", 4, "abcd..."},
		{"a b c d e", 5, "a b c..."},
		{"", 10, ""},
	} {
		if got := CleanText(tc.in, tc.max); got != tc.want {
			t.Errorf("CleanText(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
		}
	}
}

func TestSchemeAndLooksLikeHostTellAddressesFromPaths(t *testing.T) {
	for _, tc := range []struct {
		in       string
		scheme   string
		likeHost bool
	}{
		{"https://example.com", "https", false},
		{"HTTP://example.com", "http", false},
		{"file:///etc/passwd", "file", false},
		{"localhost:3000", "", true},
		{"127.0.0.1:8080", "", true},
		{"example.com/docs", "", true},
		{"README.md", "", true},
		{"docs/guide.html", "", false},
		{"", "", false},
		{"  ", "", false},
	} {
		if got := Scheme(tc.in); got != tc.scheme {
			t.Errorf("Scheme(%q) = %q, want %q", tc.in, got, tc.scheme)
		}
		if got := LooksLikeHost(tc.in); got != tc.likeHost {
			t.Errorf("LooksLikeHost(%q) = %v, want %v", tc.in, got, tc.likeHost)
		}
	}
}

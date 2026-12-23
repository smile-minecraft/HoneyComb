package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestImagePathStaysInTheProject(t *testing.T) {
	for _, test := range []struct {
		document, address, want string
	}{
		{"README.md", "docs/x.png", "docs/x.png"},
		{"docs/guide.md", "x.png", "docs/x.png"},
		{"docs/guide.md", "../logo.png", "logo.png"},
		{"docs/guide.md", "/assets/logo.png", "assets/logo.png"},
		{"README.md", "./my%20shot.png?raw=true#top", "my shot.png"},
		{"README.md", "../outside.png", ""},
		{"docs/guide.md", "../../outside.png", ""},
		{"docs/guide.md", "/../outside.png", ""},
		{"README.md", "%2e%2e/outside.png", ""},
		{"README.md", "https://example.com/x.png", ""},
		{"README.md", "//example.com/x.png", ""},
		{"README.md", "data:image/png;base64,AAAA", ""},
		{"README.md", "file:///etc/x.png", ""},
		{"README.md", `C:\x.png`, ""},
		{"README.md", "C:/x.png", ""},
		{"README.md", "", ""},
		{"", "x.png", ""},
	} {
		got, ok := ImagePath(test.document, test.address)
		if got != test.want || ok != (test.want != "") {
			t.Errorf("ImagePath(%q, %q) = %q, %v, want %q", test.document, test.address, got, ok, test.want)
		}
	}
}

func TestReadImageRefusesWhatIsNotAPictureOfTheProject(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"project/docs/x.png": "picture", "secret.png": "secret"} {
		if err := os.WriteFile(filepath.Join(base, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := ReadImage(root, "docs/x.png", 7); err != nil || string(data) != "picture" {
		t.Fatalf("ReadImage = %q, %v, want the file", data, err)
	}
	if _, err := ReadImage(root, "docs/x.png", 6); !errors.Is(err, ErrImageRefused) {
		t.Errorf("a file over the limit: err = %v, want it refused", err)
	}
	if _, err := ReadImage(root, "docs", 100); !errors.Is(err, ErrImageRefused) {
		t.Errorf("a folder: err = %v, want it refused", err)
	}
	if _, err := ReadImage(root, "../secret.png", 100); !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("a path out of the project: err = %v, want ErrOutsideRoot", err)
	}
	if _, err := ReadImage(root, "docs/none.png", 100); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: err = %v, want ErrNotExist", err)
	}
	if runtime.GOOS == "windows" {
		return // a link needs a privilege there
	}
	for link, target := range map[string]string{
		"docs/link.png": "../../secret.png",
		"docs/up":       "../..",
	} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"docs/link.png", "docs/up/secret.png"} {
		if data, err := ReadImage(root, rel, 100); err == nil {
			t.Errorf("ReadImage(%q) followed a link out of the project: %q", rel, data)
		}
	}
}

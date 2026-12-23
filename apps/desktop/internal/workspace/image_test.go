package workspace

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/image/bmp"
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

func TestIsImagePathAndIsSVGPath(t *testing.T) {
	imagePaths := []string{
		"a.png", "A.PNG", "dir/photo.jpg", "dir/photo.JPEG",
		"anim.gif", "hero.webp", "icon.bmp", "logo.svg", "LOGO.SVG",
	}
	for _, p := range imagePaths {
		if !IsImagePath(p) {
			t.Errorf("IsImagePath(%q) = false, want true", p)
		}
	}
	nonImagePaths := []string{
		"", "README.md", "main.go", "index.html", "archive.tar.gz", "png", ".gitignore",
	}
	for _, p := range nonImagePaths {
		if IsImagePath(p) {
			t.Errorf("IsImagePath(%q) = true, want false", p)
		}
	}
	if !IsSVGPath("assets/logo.SVG") || !IsSVGPath("icon.svg") {
		t.Error("IsSVGPath did not recognize .svg extensions")
	}
	if IsSVGPath("photo.png") || IsSVGPath("svg") {
		t.Error("IsSVGPath matched a non-SVG path")
	}
}

func TestReadImageInfoExtractsMetadataAndEnforcesLimits(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}

	img := image.NewRGBA(image.Rect(0, 0, 24, 12))
	img.Set(0, 0, color.RGBA{R: 200, G: 100, B: 50, A: 255})

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "banner.png"), pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	var bmpBuf bytes.Buffer
	if err := bmp.Encode(&bmpBuf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "tile.bmp"), bmpBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>`)
	if err := os.WriteFile(filepath.Join(root, "assets", "mark.svg"), svgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	data, meta, err := ReadImageInfo(root, "assets/banner.png", 0)
	if err != nil {
		t.Fatalf("ReadImageInfo(png): %v", err)
	}
	if len(data) != meta.Bytes || meta.Width != 24 || meta.Height != 12 || meta.Format != "png" || meta.SVG {
		t.Errorf("png meta = %+v, want 24x12 png non-SVG", meta)
	}

	_, bmpMeta, err := ReadImageInfo(root, "assets/tile.bmp", 0)
	if err != nil {
		t.Fatalf("ReadImageInfo(bmp): %v", err)
	}
	if bmpMeta.Width != 24 || bmpMeta.Height != 12 || bmpMeta.Format != "bmp" || bmpMeta.SVG {
		t.Errorf("bmp meta = %+v, want 24x12 bmp non-SVG", bmpMeta)
	}

	_, svgMeta, err := ReadImageInfo(root, "assets/mark.svg", 0)
	if err != nil {
		t.Fatalf("ReadImageInfo(svg): %v", err)
	}
	if !svgMeta.SVG || svgMeta.Format != "svg" || svgMeta.Bytes != len(svgBytes) {
		t.Errorf("svg meta = %+v, want SVG format with %d bytes", svgMeta, len(svgBytes))
	}

	if _, _, err := ReadImageInfo(root, "assets/banner.png", 8); !errors.Is(err, ErrImageRefused) {
		t.Errorf("ReadImageInfo over limit err = %v, want ErrImageRefused", err)
	}
	if _, _, err := ReadImageInfo(root, "../outside.png", 0); !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("ReadImageInfo outside root err = %v, want ErrOutsideRoot", err)
	}
}

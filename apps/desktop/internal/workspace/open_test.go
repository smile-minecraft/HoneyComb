package workspace

import (
	"os"
	"slices"
	"testing"
)

func TestOpenCommandPassesThePathAsOneArgument(t *testing.T) {
	name := "/w/a b; rm -rf $HOME & x.txt"
	for _, test := range []struct {
		goos, path string
		mode       os.FileMode
		program    string
		args       []string
	}{
		{"linux", name, 0o644, "xdg-open", []string{name}},
		{"darwin", name, 0o644, "open", []string{name}},
		{"darwin", "/w/run.sh", 0o755, "open", []string{"-t", "/w/run.sh"}},
		{"windows", `C:\w\a & b.txt`, 0o644, "rundll32.exe", []string{"url.dll,FileProtocolHandler", `C:\w\a & b.txt`}},
		{"windows", `C:\w\run.BAT`, 0o644, "notepad.exe", []string{`C:\w\run.BAT`}},
	} {
		program, args, err := openCommand(test.goos, test.path, test.mode)
		if err != nil || program != test.program || !slices.Equal(args, test.args) {
			t.Errorf("openCommand(%s, %q) = %s %q, %v", test.goos, test.path, program, args, err)
		}
	}
	if _, _, err := openCommand("linux", "/w/app.desktop", 0o644); err == nil {
		t.Error("a launcher would be started")
	}
}

func TestOpenExternallyRefusesPathsOutsideTheRoot(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"../x", "/etc/passwd", "."} {
		if err := OpenExternally(root, path); err == nil {
			t.Errorf("OpenExternally(%q) was accepted", path)
		}
	}
}

package accountcap

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestPiMCPExtensionSourceCarriesTheContract(t *testing.T) {
	source := piMCPExtensionSource
	for _, want := range []string{
		piMCPExtensionEnvCommand,
		piMCPExtensionEnvSocket,
		piMCPExtensionEnvToken,
		"mcp-cap",
		"export default",
		"registerTool",
		"tools/list",
		"tools/call",
		"session_start",
		"session_shutdown",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("the extension source does not mention %q", want)
		}
	}
	for _, unwanted := range []string{"http://", "https://"} {
		if strings.Contains(source, unwanted) {
			t.Errorf("the extension source names %q, but the broker is reached over stdio", unwanted)
		}
	}
	if strings.Contains(source, "require(") {
		t.Errorf("the extension source loads a module of its own")
	}
}

func TestMaterializePiMCPExtension(t *testing.T) {
	cacheDir := t.TempDir()
	path, err := MaterializePiMCPExtension(cacheDir)
	if err != nil {
		t.Fatalf("MaterializePiMCPExtension() error = %v", err)
	}
	want := filepath.Join(cacheDir, PiMCPExtensionName)
	if path != want {
		t.Fatalf("MaterializePiMCPExtension() = %q, want %q", path, want)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the extension: %v", err)
	}
	if string(data) != piMCPExtensionSource {
		t.Fatalf("the extension on disk is %d bytes, want %d", len(data), len(piMCPExtensionSource))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the extension: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != piMCPExtensionFileMode {
		t.Errorf("the extension has mode %v, want %v", info.Mode().Perm(), os.FileMode(piMCPExtensionFileMode))
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("read the cache folder: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != PiMCPExtensionName {
		t.Fatalf("the cache folder holds %d entries, want only %s", len(entries), PiMCPExtensionName)
	}
}

func TestMaterializePiMCPExtensionLeavesAnUpToDateFileAlone(t *testing.T) {
	cacheDir := t.TempDir()
	first, err := MaterializePiMCPExtension(cacheDir)
	if err != nil {
		t.Fatalf("MaterializePiMCPExtension() error = %v", err)
	}
	before, err := os.Stat(first)
	if err != nil {
		t.Fatalf("stat the extension: %v", err)
	}
	second, err := MaterializePiMCPExtension(cacheDir)
	if err != nil {
		t.Fatalf("MaterializePiMCPExtension() error = %v", err)
	}
	if second != first {
		t.Fatalf("MaterializePiMCPExtension() = %q, want %q", second, first)
	}
	after, err := os.Stat(second)
	if err != nil {
		t.Fatalf("stat the extension: %v", err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("the extension was written again although it was up to date")
	}
}

func TestMaterializePiMCPExtensionReplacesAStaleFile(t *testing.T) {
	cacheDir := t.TempDir()
	path := filepath.Join(cacheDir, PiMCPExtensionName)
	if err := os.WriteFile(path, []byte("// an older extension\n"), 0o600); err != nil {
		t.Fatalf("write the stale extension: %v", err)
	}
	got, err := MaterializePiMCPExtension(cacheDir)
	if err != nil {
		t.Fatalf("MaterializePiMCPExtension() error = %v", err)
	}
	if got != path {
		t.Fatalf("MaterializePiMCPExtension() = %q, want %q", got, path)
	}
	data, err := os.ReadFile(got)
	if err != nil {
		t.Fatalf("read the extension: %v", err)
	}
	if string(data) != piMCPExtensionSource {
		t.Errorf("the extension on disk was not replaced by the current source")
	}
}

func TestMaterializePiMCPExtensionConcurrent(t *testing.T) {
	cacheDir := t.TempDir()
	const workers = 16
	type result struct {
		path string
		err  error
	}
	results := make([]result, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			path, err := MaterializePiMCPExtension(cacheDir)
			results[i] = result{path: path, err: err}
		}(i)
	}
	close(start)
	wg.Wait()
	for i, got := range results {
		if got.err != nil {
			t.Fatalf("worker %d: MaterializePiMCPExtension() error = %v", i, got.err)
		}
		if got.path != results[0].path {
			t.Fatalf("worker %d: path = %q, want %q", i, got.path, results[0].path)
		}
	}
	data, err := os.ReadFile(results[0].path)
	if err != nil {
		t.Fatalf("read the extension: %v", err)
	}
	if string(data) != piMCPExtensionSource {
		t.Fatalf("a concurrent call left %d bytes on disk, want %d", len(data), len(piMCPExtensionSource))
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("read the cache folder: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != PiMCPExtensionName {
		t.Fatalf("the cache folder holds %d entries after %d concurrent calls, want only %s", len(entries), workers, PiMCPExtensionName)
	}
}

func TestMaterializePiMCPExtensionRefusesAnEmptyCacheFolder(t *testing.T) {
	if _, err := MaterializePiMCPExtension("   "); err == nil {
		t.Fatal("MaterializePiMCPExtension() error = nil, want a refusal")
	}
}

func TestWithPiExtensionArgs(t *testing.T) {
	const ext = "/cache/pi-honeycomb-mcp-extension.ts"
	cases := []struct {
		name string
		args []string
		ext  string
		want []string
	}{
		{
			name: "no arguments",
			ext:  ext,
			want: []string{"--extension", ext},
		},
		{
			name: "arguments of the person",
			args: []string{"--model", "a-model"},
			ext:  ext,
			want: []string{"--model", "a-model", "--extension", ext},
		},
		{
			name: "already named",
			args: []string{"--extension", ext},
			ext:  ext,
			want: []string{"--extension", ext},
		},
		{
			name: "already named with the short flag",
			args: []string{"-e", ext},
			ext:  ext,
			want: []string{"-e", ext},
		},
		{
			name: "already named with equals",
			args: []string{"--extension=" + ext},
			ext:  ext,
			want: []string{"--extension=" + ext},
		},
		{
			name: "already named with the short flag and equals",
			args: []string{"-e=" + ext},
			ext:  ext,
			want: []string{"-e=" + ext},
		},
		{
			name: "another extension",
			args: []string{"--extension", "/other/extension.ts"},
			ext:  ext,
			want: []string{"--extension", "/other/extension.ts", "--extension", ext},
		},
		{
			name: "the same extension written with a dot",
			args: []string{"--extension", "/cache/./pi-honeycomb-mcp-extension.ts"},
			ext:  ext,
			want: []string{"--extension", "/cache/./pi-honeycomb-mcp-extension.ts"},
		},
		{
			name: "a flag without its value",
			args: []string{"--extension"},
			ext:  ext,
			want: []string{"--extension", "--extension", ext},
		},
		{
			name: "no extension to add",
			args: []string{"--model", "a-model"},
			ext:  "",
			want: []string{"--model", "a-model"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := WithPiExtensionArgs(tc.args, tc.ext)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("WithPiExtensionArgs(%v, %q) = %v, want %v", tc.args, tc.ext, got, tc.want)
			}
			if again := WithPiExtensionArgs(got, tc.ext); !slices.Equal(again, got) {
				t.Fatalf("WithPiExtensionArgs() is not idempotent: %v then %v", got, again)
			}
		})
	}
}

func TestWithPiExtensionArgsLeavesTheCallerArgumentsAlone(t *testing.T) {
	args := []string{"--model", "a-model"}
	_ = WithPiExtensionArgs(args, "/cache/pi-honeycomb-mcp-extension.ts")
	if !slices.Equal(args, []string{"--model", "a-model"}) {
		t.Fatalf("WithPiExtensionArgs() changed the arguments it was given: %v", args)
	}
}

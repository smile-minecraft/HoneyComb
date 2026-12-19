// Command honeycomb-studio opens the native HoneyComb Studio window.
//
// The window is drawn by the MyGo native UI toolkit: pure Go, no cgo and no
// web view. Until the honeycombd link lands, the window runs on the built-in
// demo workspace. Closing the window quits the app.
//
//	go run ./apps/desktop/cmd/honeycomb-studio
//	go run ./apps/desktop/cmd/honeycomb-studio -render studio.png -view kanban
package main

import (
	"errors"
	"flag"
	"fmt"
	"image/png"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// Version is the Studio build version.
const Version = "0.1.0"

// options are the parsed command line flags.
type options struct {
	render  string
	view    string
	theme   string
	width   int
	height  int
	scale   float64
	version bool
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run parses the flags and either renders one frame to a PNG file or opens
// the native window and blocks until it closes.
func run(args []string, stdout, stderr io.Writer) int {
	opts, err := parseFlags(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if opts.version {
		fmt.Fprintf(stdout, "HoneyComb Studio %s\n", Version)
		return 0
	}
	model, err := newModel(opts)
	if err != nil {
		fmt.Fprintf(stderr, "honeycomb-studio: %v\n", err)
		return 1
	}
	if opts.render != "" {
		if err := renderPNG(model, opts); err != nil {
			fmt.Fprintf(stderr, "honeycomb-studio: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "rendered %dx%d to %s\n", opts.width, opts.height, opts.render)
		return 0
	}
	if err := openWindow(model, opts); err != nil {
		fmt.Fprintf(stderr, "honeycomb-studio: %v\n", err)
		return 1
	}
	return 0
}

// parseFlags reads the command line.
func parseFlags(args []string, stderr io.Writer) (options, error) {
	flags := flag.NewFlagSet("honeycomb-studio", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var opts options
	flags.StringVar(&opts.render, "render", "", "render one frame of the window to this PNG file instead of opening it")
	flags.StringVar(&opts.view, "view", "", "stage view to start on: hex_map, kanban or conversation")
	flags.StringVar(&opts.theme, "theme", "", "theme id to start with, such as midnight-plum-dark or daylight-honeycomb")
	flags.IntVar(&opts.width, "width", studio.DefaultWindowWidth, "window width in DIPs")
	flags.IntVar(&opts.height, "height", studio.DefaultWindowHeight, "window height in DIPs")
	flags.Float64Var(&opts.scale, "scale", 2, "device pixels per DIP of -render")
	flags.BoolVar(&opts.version, "version", false, "print the version and exit")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "honeycomb-studio: unexpected arguments: %s\n", strings.Join(flags.Args(), " "))
		return options{}, errors.New("unexpected arguments")
	}
	if opts.width < studio.MinWindowWidth || opts.height < studio.MinWindowHeight {
		fmt.Fprintf(stderr, "honeycomb-studio: window must be at least %dx%d\n", studio.MinWindowWidth, studio.MinWindowHeight)
		return options{}, errors.New("window too small")
	}
	if opts.scale <= 0 || opts.scale > 4 {
		fmt.Fprintf(stderr, "honeycomb-studio: -scale must be in (0, 4]\n")
		return options{}, errors.New("bad scale")
	}
	if opts.view != "" && !stage.View(opts.view).IsValid() {
		fmt.Fprintf(stderr, "honeycomb-studio: unknown view %q\n", opts.view)
		return options{}, errors.New("unknown view")
	}
	return opts, nil
}

// newModel assembles the demo shell and applies the start options.
func newModel(opts options) (*studio.Model, error) {
	model, err := studio.NewDemoModel(nil, hostPlatform())
	if err != nil {
		return nil, err
	}
	shell := model.Shell()
	if opts.theme != "" {
		if _, err := shell.SelectTheme(opts.theme); err != nil {
			return nil, err
		}
	}
	if opts.view != "" {
		if err := shell.SetStageView(stage.View(opts.view)); err != nil {
			return nil, err
		}
	}
	if err := shell.ResizeWindow(float64(opts.width), float64(opts.height)); err != nil {
		return nil, err
	}
	return model, nil
}

// renderPNG renders one frame of the window headlessly.
func renderPNG(model *studio.Model, opts options) error {
	img := ui.Render(model.View, opts.width, opts.height, float32(opts.scale))
	if img == nil {
		return errors.New("render produced no image")
	}
	file, err := os.Create(opts.render)
	if err != nil {
		return err
	}
	if err := png.Encode(file, img); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// openWindow opens the native window and runs the app until it quits.
func openWindow(model *studio.Model, opts options) error {
	background := model.Shell().ActivePalette().BgCanvas
	if !strings.HasPrefix(background, "#") {
		background = ""
	}
	appearance := func(dark bool) {
		if dark {
			mygo.Theme.SetSource(mygo.ThemeDark)
		} else {
			mygo.Theme.SetSource(mygo.ThemeLight)
		}
	}
	appearance(model.Palette().Dark)
	model.OnAppearance(appearance)
	mygo.App.WhenReady(func() {
		window := mygo.NewWindow(mygo.WindowOptions{
			Title:           "HoneyComb Studio",
			Width:           opts.width,
			Height:          opts.height,
			MinWidth:        studio.MinWindowWidth,
			MinHeight:       studio.MinWindowHeight,
			BackgroundColor: background,
			StateKey:        "honeycomb-studio",
			Content:         ui.View(model.View),
		})
		window.OnClosed(func() {
			_ = model.Shell().Shutdown()
		})
	})
	return mygo.App.Run()
}

// hostPlatform maps the running OS onto the shell's menu platform.
func hostPlatform() app.Platform {
	switch runtime.GOOS {
	case "darwin":
		return app.PlatformMacOS
	case "windows":
		return app.PlatformWindows
	default:
		return app.PlatformLinux
	}
}

// Command honeycomb-studio opens the native HoneyComb Studio window.
//
// The window is drawn by the MyGo native UI toolkit: pure Go, no cgo and no
// web view. It connects to a running honeycombd over its local unix socket when
// one is available, and falls back to the built-in demo workspace otherwise.
// Closing the window quits the app.
//
//	go run ./apps/desktop/cmd/honeycomb-studio
//	go run ./apps/desktop/cmd/honeycomb-studio -render studio.png -view kanban
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/browser"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Version is the Studio build version. Release builds set it with -ldflags.
var Version = "dev"

// Daemon socket discovery timeouts.
const (
	autoProbeTimeout     = 400 * time.Millisecond
	explicitProbeTimeout = 2 * time.Second
	liveOpenTimeout      = 5 * time.Second
)

// options are the parsed command line flags.
type options struct {
	render  string
	view    string
	deck    string
	theme   string
	socket  string
	dataDir string
	root    string
	config  string
	demo    bool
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
		fmt.Fprintf(stdout, "HoneyComb Studio %s\n", studioVersion())
		return 0
	}
	if opts.sharesDefaults() && !mygo.App.RequestSingleInstanceLock() {
		// The Studio that runs comes to the front instead: two of them would
		// end the daemon under each other.
		return 0
	}
	var mainWindow *mygo.Window
	model, err := newModel(opts, func(locale i18n.Locale) (string, error) {
		return pickProjectFolder(mainWindow, locale)
	})
	if err != nil {
		fmt.Fprintf(stderr, "honeycomb-studio: %v\n", err)
		return 1
	}
	if opts.render != "" {
		err := renderPNG(model, opts)
		model.Close()
		_ = model.Shell().Shutdown()
		if err != nil {
			fmt.Fprintf(stderr, "honeycomb-studio: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "rendered %dx%d to %s\n", opts.width, opts.height, opts.render)
		return 0
	}
	if err := openWindow(model, opts, &mainWindow); err != nil {
		model.Close()
		_ = model.Shell().Shutdown()
		fmt.Fprintf(stderr, "honeycomb-studio: %v\n", err)
		return 1
	}
	return 0
}

// sharesDefaults reports whether the options lead to the window and the daemon
// that every plain start of Studio leads to.
func (o options) sharesDefaults() bool {
	return o.render == "" && o.dataDir == "" && o.socket == "" && !o.demo
}

// parseFlags reads the command line.
func parseFlags(args []string, stderr io.Writer) (options, error) {
	flags := flag.NewFlagSet("honeycomb-studio", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var opts options
	flags.StringVar(&opts.render, "render", "", "render one frame of the window to this PNG file instead of opening it")
	flags.StringVar(&opts.view, "view", "", "stage view to start on: hex_map, kanban or conversation")
	flags.StringVar(&opts.deck, "deck", "", "deck tab or surface to start on: files, editor, diff, browser, terminal or pullRequest")
	flags.StringVar(&opts.theme, "theme", "", "theme id to start with, such as midnight-plum-dark or daylight-honeycomb")
	flags.StringVar(&opts.socket, "socket", "", "unix socket path of a running honeycombd")
	flags.StringVar(&opts.dataDir, "data-dir", "", "honeycombd data directory holding honeycombd.sock")
	flags.StringVar(&opts.root, "root", "", "project root directory shown in the deck when no daemon project is active")
	flags.StringVar(&opts.config, "config", "", "path to the Studio JSON configuration file")
	flags.BoolVar(&opts.demo, "demo", false, "start in the built-in demo workspace without probing honeycombd")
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

// newModel connects the window to a local honeycombd, starting one when none
// answers, and opens the studio model. Without a daemon the window opens a
// clean empty workspace; -demo is the only way to open the sample workspace.
func newModel(opts options, pickFolder func(i18n.Locale) (string, error)) (*studio.Model, error) {
	dataDir := resolveDataDir(opts.dataDir)
	starter := &daemonStarter{dataDir: dataDir, version: packagedVersion()}
	link, demoReason := prepareDaemon(opts, starter)
	config, notice := configPath(opts, dataDir)
	ctx, cancel := context.WithTimeout(context.Background(), liveOpenTimeout)
	defer cancel()

	openOpts := studio.Options{
		Platform:     hostPlatform(),
		Link:         link,
		DemoReason:   demoReason,
		Root:         opts.root,
		ConfigPath:   config,
		Standalone:   !opts.demo,
		DataDir:      dataDir,
		DaemonBinary: findHoneycombd(),
		PickFolder:   pickFolder,
		// A daemon that needs longer than the head start, as the first one of
		// an install does, joins the open window.
		KeepStarting: opts.render == "" && opts.socket == "" && !opts.demo,
	}
	if opts.socket == "" {
		// A window on an explicit socket has no other daemon to start.
		openOpts.StartDaemon = starter.connect
	}
	model, err := studio.Open(ctx, openOpts)
	if err != nil {
		if link != nil {
			_ = link.Close()
		}
		if opts.socket != "" || opts.demo {
			return nil, err
		}
		openOpts.Link = nil
		openOpts.DemoReason = fmt.Sprintf("honeycombd snapshot failed: %v", err)
		model, err = studio.Open(ctx, openOpts)
		if err != nil {
			return nil, err
		}
	}

	shell := model.Shell()
	if opts.theme != "" {
		if _, err := shell.SelectTheme(opts.theme); err != nil {
			model.Close()
			_ = shell.Shutdown()
			return nil, err
		}
	}
	if opts.view != "" {
		if err := model.ShowView(stage.View(opts.view)); err != nil {
			model.Close()
			_ = shell.Shutdown()
			return nil, err
		}
	}
	if opts.deck != "" {
		if err := openDeckSurface(shell, opts.deck); err != nil {
			model.Close()
			_ = shell.Shutdown()
			return nil, err
		}
	}
	if err := shell.ResizeWindow(float64(opts.width), float64(opts.height)); err != nil {
		model.Close()
		_ = shell.Shutdown()
		return nil, err
	}
	if notice != "" {
		model.Notify(notice)
	}
	return model, nil
}

// configFileName is the file of the data directory that keeps the theme, the
// layout and the other window settings.
const configFileName = "studio.json"

// configPath names the settings file of the window, and what the user has to
// know about it. Rendering a frame and the demo workspace leave no traces
// unless -config asks for a file. Settings that can not be read are set aside,
// and a folder that takes no file leaves them in memory: neither may keep the
// app shut.
func configPath(opts options, dataDir string) (path, notice string) {
	if opts.config != "" || opts.render != "" || opts.demo {
		return opts.config, ""
	}
	path = filepath.Join(dataDir, configFileName)
	if _, err := app.LoadConfig(path); err != nil {
		aside := path + ".broken"
		if renameErr := os.Rename(path, aside); renameErr != nil {
			return "", fmt.Sprintf("Window settings are not kept: %v", errors.Join(err, renameErr))
		}
		notice = "The window settings could not be read and start over. The old ones are in " + aside
	}
	if err := tryWrite(dataDir); err != nil {
		return "", fmt.Sprintf("Window settings are not kept: %v", err)
	}
	return path, notice
}

// tryWrite reports why a folder takes no new file.
func tryWrite(dir string) error {
	if err := client.MakeDataDir(dir); err != nil {
		return err
	}
	probe, err := os.CreateTemp(dir, ".honeycomb-studio-*.probe")
	if err != nil {
		return err
	}
	return errors.Join(probe.Close(), os.Remove(probe.Name()))
}

// pickProjectFolder opens the native folder dialog and returns the chosen
// folder, or an empty path when the user cancels.
func pickProjectFolder(parent *mygo.Window, locale i18n.Locale) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: parent,
		Title:  i18n.T(locale, "Add a project"), ButtonLabel: i18n.T(locale, "Add Project"), Message: i18n.T(locale, "Choose the folder your agents should work in."),
		Directory: true, CreateDirectories: true,
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

// prepareDaemon connects the window to a honeycombd, starting one when none
// answers. It returns the link and, when the window stays without a daemon, the
// reason the Services page and the wizard show. A headless render never starts
// a daemon, and an explicit -socket names the only daemon a window may use.
func prepareDaemon(opts options, starter *daemonStarter) (*daemonlink.Link, string) {
	if opts.demo {
		return nil, "demo mode requested"
	}
	if link, reason := discoverDaemon(opts); link != nil {
		if opts.render != "" || opts.socket != "" || !starter.outdated(link) {
			return link, ""
		}
		// The starter replaces it, and may go on doing so in the open window.
		_ = link.Close()
	} else if opts.render != "" || opts.socket != "" {
		return nil, reason
	}
	if findHoneycombd() == "" {
		return nil, "honeycombd was not found beside Studio, in " + envDaemonBin + " or on PATH"
	}
	ctx, cancel := context.WithTimeout(context.Background(), daemonHeadStart)
	defer cancel()
	link, err := starter.connect(ctx)
	if err != nil {
		return nil, err.Error()
	}
	return link, ""
}

// discoverDaemon probes candidate unix socket paths for a healthy honeycombd.
// When no daemon responds, it returns nil and a clear reason for demo mode.
func discoverDaemon(opts options) (*daemonlink.Link, string) {
	if opts.demo {
		return nil, "demo mode requested"
	}
	explicit := strings.TrimSpace(opts.socket)
	if explicit != "" {
		return probeDaemonSocket(explicit, explicitProbeTimeout)
	}
	candidates := candidateSockets(opts.dataDir)
	lastReason := "honeycombd is not connected"
	for _, sock := range candidates {
		if _, err := os.Stat(sock); err != nil {
			continue
		}
		link, reason := probeDaemonSocket(sock, autoProbeTimeout)
		if link != nil {
			return link, ""
		}
		if reason != "" {
			lastReason = reason
		}
	}
	return nil, lastReason
}

// candidateSockets lists the unix socket paths Studio checks in priority order.
func candidateSockets(dataDirFlag string) []string {
	var candidates []string
	seen := map[string]bool{}
	add := func(path string) {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			return
		}
		abs, err := filepath.Abs(trimmed)
		if err == nil {
			trimmed = abs
		}
		if !seen[trimmed] {
			seen[trimmed] = true
			candidates = append(candidates, trimmed)
		}
	}
	add(os.Getenv("HONEYCOMB_SOCKET"))
	if dir := strings.TrimSpace(dataDirFlag); dir != "" {
		add(filepath.Join(dir, "honeycombd.sock"))
	} else if dir := strings.TrimSpace(os.Getenv("HONEYCOMB_DATA_DIR")); dir != "" {
		add(filepath.Join(dir, "honeycombd.sock"))
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".honeycomb", "honeycombd.sock"))
	}
	add(filepath.Join(os.TempDir(), "honeycombd.sock"))
	return candidates
}

// probeDaemonSocket dials sock and verifies system.health returns OK within
// timeout. The link outlives the probe, so its own calls get the usual time: a
// daemon that is busy for a moment is not gone.
func probeDaemonSocket(sock string, timeout time.Duration) (*daemonlink.Link, string) {
	socket, err := filepath.Abs(sock)
	if err != nil {
		return nil, fmt.Sprintf("resolve the honeycomb socket path: %v", err)
	}
	if err := client.CheckSocketPathLength(socket); err != nil {
		return nil, err.Error()
	}
	link, err := daemonlink.Dial(app.Endpoint{SocketPath: sock}, daemonlink.DefaultTimeout)
	if err != nil {
		return nil, fmt.Sprintf("honeycombd at %s unavailable: %v", sock, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	health, err := link.Health(ctx)
	if err != nil || !health.OK {
		_ = link.Close()
		if err != nil {
			return nil, fmt.Sprintf("honeycombd at %s unavailable: %v", sock, err)
		}
		return nil, fmt.Sprintf("honeycombd at %s is starting or ending", sock)
	}
	return link, ""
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
func openWindow(model *studio.Model, opts options, mainWindow **mygo.Window) error {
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
	model.OpenOnboardingOnFirstRun()
	var desk *studioWindow
	// Registered before the app runs, so a click on a notification of an
	// earlier run that starts the app is not lost.
	mygo.App.OnNotificationClick(func(id string) {
		model.OpenNotification(id)
		if desk != nil {
			desk.show()
		}
	})
	mygo.App.OnSecondInstance(func([]string, string) {
		if desk != nil {
			desk.show()
		}
	})
	installUpdates(model)
	mygo.App.WhenReady(func() {
		window := mygo.NewWindow(mygo.WindowOptions{
			Title:           "HoneyComb",
			Width:           opts.width,
			Height:          opts.height,
			MinWidth:        studio.MinWindowWidth,
			MinHeight:       studio.MinWindowHeight,
			BackgroundColor: background,
			TitleBarStyle:   mygo.TitleBarHidden,
			TitleBarHeight:  stage.HeaderHeight,
			StateKey:        "honeycomb-studio",
			Content:         ui.View(model.View),
		})
		*mainWindow = window
		model.SetBrowserHost(browser.NewMyGoHost(window))
		desk = newStudioWindow(model, window)
		if err := desk.install(); err != nil {
			fmt.Fprintf(os.Stderr, "honeycomb-studio: menu bar item unavailable: %v\n", err)
		}
		desk.callForAttention()
		desk.endDaemonOnQuit()
		installMenu(desk)
		window.OnClosed(func() {
			model.Close()
			_ = model.Shell().Shutdown()
		})
	})
	return mygo.App.Run()
}

// openDeckSurface activates a deck tab or opens a surface from -deck.
func openDeckSurface(shell *app.Shell, name string) error {
	if name == string(deck.TabEditor) {
		if err := shell.Deck().Editor().SetMode(deck.EditorModeCode); err != nil {
			return err
		}
		return shell.Deck().Activate(deck.TabEditor)
	}
	_, err := shell.Deck().OpenSurface(name)
	return err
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

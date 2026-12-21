// Command honeycomb-companion is the HoneyComb mobile companion app: the MyGo
// native UI of the Bots, Hive, Approvals and Usage tabs, paired with a
// honeycombd broker over its companion event stream.
//
// The same main package is the iOS and Android host: the mygo CLI builds it
// for phones from mygo.json beside this file (see README.md). On a desktop it
// opens a phone sized window, which is how the UI is developed and checked.
//
//	go run ./apps/mobile/cmd/honeycomb-companion
//	go run ./apps/mobile/cmd/honeycomb-companion -render companion.png -tab usage
//	HONEYCOMB_PAIRING_SECRET=... go run ./apps/mobile/cmd/honeycomb-companion \
//	    -endpoint wss://hive.example.ts.net/companion/events -session pair-1
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"io"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/mobileui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/session"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Version is the companion build version.
const Version = "0.1.0"

// SecretEnv names the environment variable that carries the pairing code for
// a pairing made from the command line. The code never travels as a flag,
// where other users of the machine could read it from the process list.
const SecretEnv = "HONEYCOMB_PAIRING_SECRET"

// Notice lines of the companion. The operator reads what the screen can offer;
// the error text of the broker and of the session stays in the log.
const (
	genuiSnapshotFailedNotice = "Could not reload the decision cards."
	genuiUpdateSkippedNotice  = "A card update could not be applied."
)

// Window size of the desktop development window, in DIPs: an iPhone screen.
const (
	defaultWidth  = 390
	defaultHeight = 844
)

// errNotPaired reports a diff request before any pairing.
var errNotPaired = errors.New("not paired with a broker")

// options are the parsed command line flags.
type options struct {
	endpoint      string
	sessionID     string
	allowLoopback bool
	render        string
	tab           string
	theme         string
	width         int
	height        int
	scale         float64
	version       bool
}

func main() {
	os.Exit(run(os.Args[1:], os.Getenv(SecretEnv), os.Stdout, os.Stderr))
}

// run parses the flags and either renders one frame to a PNG file or opens
// the app and blocks until it quits.
func run(args []string, secret string, stdout, stderr io.Writer) int {
	opts, err := parseFlags(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if opts.version {
		fmt.Fprintf(stdout, "honeycomb-companion %s (protocol=%s)\n", Version, protocol.Version)
		return 0
	}
	c, err := newCompanion(opts, log.New(stderr, "honeycomb-companion: ", 0))
	if err != nil {
		fmt.Fprintf(stderr, "honeycomb-companion: %v\n", err)
		return 1
	}
	defer c.stop()
	if opts.endpoint != "" {
		if err := c.connect(mobileui.PairRequest{Endpoint: opts.endpoint, SessionID: opts.sessionID, Secret: secret}); err != nil {
			fmt.Fprintf(stderr, "honeycomb-companion: %v\n", err)
			return 1
		}
	}
	if opts.render != "" {
		if err := renderPNG(c.model, opts); err != nil {
			fmt.Fprintf(stderr, "honeycomb-companion: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "rendered %dx%d to %s\n", opts.width, opts.height, opts.render)
		return 0
	}
	if err := openWindow(c, opts); err != nil {
		fmt.Fprintf(stderr, "honeycomb-companion: %v\n", err)
		return 1
	}
	return 0
}

// parseFlags reads the command line.
func parseFlags(args []string, stderr io.Writer) (options, error) {
	flags := flag.NewFlagSet("honeycomb-companion", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var opts options
	flags.StringVar(&opts.endpoint, "endpoint", "", "broker event stream address (https:// or wss://); the pairing code comes from "+SecretEnv)
	flags.StringVar(&opts.sessionID, "session", "", "pairing session id shown by honeycombd")
	flags.BoolVar(&opts.allowLoopback, "allow-insecure-loopback", false, "accept a plaintext loopback test endpoint")
	flags.StringVar(&opts.render, "render", "", "render one frame to this PNG file instead of opening the app")
	flags.StringVar(&opts.tab, "tab", "", "tab to start on: bots, hive, approvals or usage")
	flags.StringVar(&opts.theme, "theme", mobileui.DefaultThemeID, "built-in theme: "+strings.Join(builtinThemeIDs(), " or "))
	flags.IntVar(&opts.width, "width", defaultWidth, "window width in DIPs")
	flags.IntVar(&opts.height, "height", defaultHeight, "window height in DIPs")
	flags.Float64Var(&opts.scale, "scale", 3, "device pixels per DIP of -render")
	flags.BoolVar(&opts.version, "version", false, "print the version and exit")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "honeycomb-companion: unexpected arguments: %s\n", strings.Join(flags.Args(), " "))
		return options{}, errors.New("unexpected arguments")
	}
	if opts.tab != "" && !app.Tab(opts.tab).IsValid() {
		fmt.Fprintf(stderr, "honeycomb-companion: unknown tab %q\n", opts.tab)
		return options{}, errors.New("unknown tab")
	}
	if _, ok := builtinPalette(opts.theme); !ok {
		fmt.Fprintf(stderr, "honeycomb-companion: unknown theme %q\n", opts.theme)
		return options{}, errors.New("unknown theme")
	}
	if opts.width < 280 || opts.height < 480 {
		fmt.Fprintf(stderr, "honeycomb-companion: window must be at least 280x480\n")
		return options{}, errors.New("window too small")
	}
	if opts.scale <= 0 || opts.scale > 4 {
		fmt.Fprintf(stderr, "honeycomb-companion: -scale must be in (0, 4]\n")
		return options{}, errors.New("bad scale")
	}
	return opts, nil
}

// builtinThemeIDs lists the ids of the built-in themes.
func builtinThemeIDs() []string {
	var ids []string
	for _, palette := range mobileui.BuiltinPalettes() {
		ids = append(ids, palette.ID)
	}
	return ids
}

// builtinPalette finds a built-in theme by id.
func builtinPalette(id string) (protocol.ThemePalette, bool) {
	for _, palette := range mobileui.BuiltinPalettes() {
		if palette.ID == id {
			return palette, true
		}
	}
	return protocol.ThemePalette{}, false
}

// companion is the running app: the controller, its view and the current
// broker session.
type companion struct {
	opts  options
	logf  func(format string, args ...any)
	ctl   *app.Controller
	model *mobileui.Model

	mu      sync.Mutex
	current *session.Session
	cancel  context.CancelFunc
	done    chan struct{}
}

// newCompanion builds the controller and the view on the chosen theme and tab.
func newCompanion(opts options, logger *log.Logger) (*companion, error) {
	palette, ok := builtinPalette(opts.theme)
	if !ok {
		return nil, fmt.Errorf("unknown theme %q", opts.theme)
	}
	theme, err := app.NewTheme(palette)
	if err != nil {
		return nil, err
	}
	c := &companion{opts: opts, logf: logger.Printf, ctl: app.NewController(theme, nil)}
	c.model, err = mobileui.NewModel(c.ctl, mobileui.Options{
		Diffs:   c,
		GenUI:   c,
		Connect: c.connect,
		Hooks: mobileui.Hooks{
			OnDecision: func(d app.ApprovalDecision) { c.logf("decision %s on %s recorded", d.Action, d.CardID) },
			OnHalt:     func() { c.logf("kill switch engaged") },
			OnResume:   func() { c.logf("kill switch released") },
		},
	})
	if err != nil {
		return nil, err
	}
	if opts.tab != "" {
		if err := c.model.SelectTab(app.Tab(opts.tab)); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// connect pairs with a broker and starts its stream, replacing any earlier
// session. Nothing is connected when the pairing does not validate.
func (c *companion) connect(req mobileui.PairRequest) error {
	s, err := session.New(c.ctl, session.Config{
		Endpoint:  req.Endpoint,
		Policy:    remote.Policy{AllowInsecureLoopback: c.opts.allowLoopback},
		SessionID: req.SessionID,
		Secret:    req.Secret,
	}, c.genuiHooks())
	if err != nil {
		return err
	}
	c.stop()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.mu.Lock()
	c.current, c.cancel, c.done = s, cancel, done
	c.mu.Unlock()
	go func() {
		defer close(done)
		if err := s.Run(ctx); err != nil {
			c.model.SetNotice(err.Error())
		}
		c.model.SetLink(mobileui.LinkState{Label: "Offline"})
	}()
	return nil
}

// genuiHooks are the callbacks of the GenUI stream of one session. The operator
// reads a line the screen can offer; the error text of the broker and of the
// session stays in the log of the companion.
func (c *companion) genuiHooks() session.Hooks {
	return session.Hooks{
		OnApplied: func(protocol.Event) { c.model.Changed() },
		OnState: func(state remote.ConnectionState) {
			c.model.SetLink(linkState(state))
		},
		OnApplyError: func(event protocol.Event, err error) {
			c.logf("skipped %s update: %v", event.Kind, err)
			c.model.SetNotice(genuiUpdateSkippedNotice)
		},
		OnSnapshot: func(snapshot protocol.GenUISnapshot) {
			c.model.Changed()
			c.logf("genui snapshot of boot %s at seq %d carries %d artifacts", snapshot.BootID, snapshot.LastSeq, len(snapshot.Artifacts))
		},
		OnSnapshotError: func(err error) {
			c.logf("genui snapshot failed: %v", err)
			c.model.SetNotice(genuiSnapshotFailedNotice)
		},
	}
}

// stop ends the current session, if any, and waits for its stream to close.
func (c *companion) stop() {
	c.mu.Lock()
	cancel, done := c.cancel, c.done
	c.cancel, c.done = nil, nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// FetchDiff downloads a diff through the current session.
func (c *companion) FetchDiff(ctx context.Context, rawURL string) (string, error) {
	c.mu.Lock()
	s := c.current
	c.mu.Unlock()
	if s == nil {
		return "", errNotPaired
	}
	return s.FetchDiff(ctx, rawURL)
}

// DispatchGenUIAction sends one GenUI action through the current session. The
// broker refuses actions from a device, so the refusal travels back to the view
// as an error it explains and rolls back.
func (c *companion) DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	c.mu.Lock()
	s := c.current
	c.mu.Unlock()
	if s == nil {
		return protocol.UIActionAck{}, errNotPaired
	}
	return s.DispatchGenUIAction(ctx, event)
}

// linkState names a connection state for the header.
func linkState(state remote.ConnectionState) mobileui.LinkState {
	switch state {
	case remote.StateConnected:
		return mobileui.LinkState{Label: "Connected", Online: true}
	case remote.StateConnecting:
		return mobileui.LinkState{Label: "Connecting"}
	case remote.StateBackoff:
		return mobileui.LinkState{Label: "Reconnecting"}
	default:
		return mobileui.LinkState{Label: "Offline"}
	}
}

// renderPNG renders one frame of the app headlessly.
func renderPNG(model *mobileui.Model, opts options) error {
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

// openWindow opens the app window and runs until the app quits. On phones the
// window fills the screen and the size flags do not apply.
func openWindow(c *companion, opts options) error {
	palette := c.model.Palette()
	if palette.Dark {
		mygo.Theme.SetSource(mygo.ThemeDark)
	} else {
		mygo.Theme.SetSource(mygo.ThemeLight)
	}
	background, _ := builtinPalette(opts.theme)
	mygo.App.WhenReady(func() {
		window := mygo.NewWindow(mygo.WindowOptions{
			Title:           "HoneyComb",
			Width:           opts.width,
			Height:          opts.height,
			MinWidth:        280,
			MinHeight:       480,
			BackgroundColor: background.BgCanvas,
			StateKey:        "honeycomb-companion",
			Content:         ui.View(c.model.View),
		})
		window.OnClosed(c.stop)
	})
	return mygo.App.Run()
}

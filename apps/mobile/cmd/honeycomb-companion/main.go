// Command honeycomb-companion is the HoneyComb mobile companion app: the MyGo
// native UI of the Bots, Hive, Agent and Usage tabs, paired with a honeycombd
// broker over its gateway client.
//
// The same main package is the iOS and Android host: the mygo CLI builds it
// for phones from mygo.json beside this file (see README.md). On a desktop it
// opens a phone sized window, which is how the UI is developed and checked.
//
//	go run ./apps/mobile/cmd/honeycomb-companion
//	go run ./apps/mobile/cmd/honeycomb-companion -render companion.png -tab usage
//	HONEYCOMB_PAIRING_SECRET=... go run ./apps/mobile/cmd/honeycomb-companion \
//	    -endpoint https://hive.example.ts.net -device "My Phone"
package main

import (
	"context"
	"encoding/json"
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
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/mobileui"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/session"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Version is the companion build version. It is a variable so a release build
// can set it through -ldflags "-X main.Version=..."; a build that names no
// version reports itself as a development one.
var Version = "dev"

// SecretEnv names the environment variable that carries the pairing code for
// a pairing made from the command line. The code never travels as a flag,
// where other users of the machine could read it from the process list.
const SecretEnv = "HONEYCOMB_PAIRING_SECRET"

// credentialKey is the key the device credential is kept under in the
// platform secure store.
const credentialKey = "device-credential"

// settingsKey is the key the broker address and the device name are kept
// under in the same platform secure store as the device credential, so a
// phone that was paired reconnects after a restart without asking again.
const settingsKey = "broker-settings"

// defaultDeviceName is the name this phone shows in the broker's device list
// when the command line does not set one.
const defaultDeviceName = "HoneyComb Phone"

// Notice lines of the companion. The operator reads what the screen can offer;
// the error text of the broker and of the session stays in the log.
const (
	genuiSnapshotFailedNotice    = "Could not reload the decision cards."
	streamUpdateSkippedNotice    = "Some changes may be missing."
	needsPairingNotice           = mobileui.PairNeedsPairingNotice
	connectionFailedNotice       = "Connection lost. Check your computer and network."
	secureStoreUnavailableNotice = "Pairing can't be saved securely. Pair again after restart."
)

// Window size of the desktop development window, in DIPs: an iPhone screen.
const (
	defaultWidth  = 390
	defaultHeight = 844
)

// errNotPaired reports a session request before any pairing.
var errNotPaired = errors.New("not paired with a broker")

// options are the parsed command line flags.
type options struct {
	endpoint      string
	deviceName    string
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
// the app and blocks until it quits. The device credential is kept in the
// platform secure store, which in a browser is the storage of the page.
func run(args []string, secret string, stdout, stderr io.Writer) int {
	return runWithSecrets(args, secret, stdout, stderr, defaultSecretStore())
}

// runWithSecrets is run over an injected secret store. Tests pass a fake one so
// they never read or write the platform keychain.
func runWithSecrets(args []string, secret string, stdout, stderr io.Writer, store secretStore) int {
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
	c, err := newCompanionWithSecrets(opts, log.New(stderr, "honeycomb-companion: ", 0), store)
	if err != nil {
		fmt.Fprintf(stderr, "honeycomb-companion: %v\n", err)
		return 1
	}
	defer c.stop()
	if opts.endpoint != "" {
		if err := c.connect(mobileui.PairRequest{Endpoint: opts.endpoint, Code: secret, DeviceName: opts.deviceName}); err != nil {
			fmt.Fprintf(stderr, "honeycomb-companion: %v\n", err)
			return 1
		}
	} else if opts.render == "" {
		// The -render path stays offline and touches nothing but the secure
		// store it was given: it neither reads saved settings nor connects.
		c.restoreStored()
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
	flags.StringVar(&opts.endpoint, "endpoint", "", "broker gateway address (https:// or wss://); the pairing code comes from "+SecretEnv)
	flags.StringVar(&opts.deviceName, "device", defaultDeviceName, "device name this phone shows in the broker device list")
	flags.BoolVar(&opts.allowLoopback, "allow-insecure-loopback", false, "accept a plaintext loopback test endpoint")
	flags.StringVar(&opts.render, "render", "", "render one frame to this PNG file instead of opening the app")
	flags.StringVar(&opts.tab, "tab", "", "tab to start on: bots, hive, agent or usage")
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
	if opts.deviceName = strings.TrimSpace(opts.deviceName); opts.deviceName == "" {
		opts.deviceName = defaultDeviceName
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

// companion is the running app: the controller, its view, the platform
// credential store and the current broker session.
type companion struct {
	opts    options
	logf    func(format string, args ...any)
	ctl     *app.Controller
	model   *mobileui.Model
	storage *remote.SecureTokenStorage
	secrets secretStore

	mu      sync.Mutex
	current *session.Session
	cancel  context.CancelFunc
	done    chan struct{}
}

// secretStore is the subset of mygo.Secrets the device credential is kept in.
// It is an interface so tests can inject a fake and never touch the platform
// keychain.
type secretStore interface {
	Set(key string, value []byte) error
	Get(key string) ([]byte, error)
	Delete(key string) error
}

// mygoSecretStore is the platform secure store of mygo.Secrets.
type mygoSecretStore struct{}

func (mygoSecretStore) Set(key string, value []byte) error { return mygo.Secrets.Set(key, value) }
func (mygoSecretStore) Get(key string) ([]byte, error)     { return mygo.Secrets.Get(key) }
func (mygoSecretStore) Delete(key string) error            { return mygo.Secrets.Delete(key) }

// secretBackend adapts a secretStore to remote.SecretBackend. A missing secret
// is reported as not found rather than as an error, and a platform without a
// secure store is reported as unavailable so the credential store keeps the
// token in memory only instead of writing it anywhere else.
type secretBackend struct {
	store secretStore
}

// Set stores value under key.
func (b secretBackend) Set(key string, value []byte) error {
	err := b.store.Set(key, value)
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			return remote.ErrSecretStoreUnavailable
		}
		return err
	}
	return nil
}

// Get reads the secret under key. A missing secret reports ok false without an
// error; a platform without a secure store reports ErrSecretStoreUnavailable.
func (b secretBackend) Get(key string) ([]byte, bool, error) {
	value, err := b.store.Get(key)
	if err != nil {
		switch {
		case errors.Is(err, mygo.ErrSecretNotFound):
			return nil, false, nil
		case errors.Is(err, errors.ErrUnsupported):
			return nil, false, remote.ErrSecretStoreUnavailable
		default:
			return nil, false, err
		}
	}
	return value, true, nil
}

// Delete removes the secret under key. A missing secret is not an error.
func (b secretBackend) Delete(key string) error {
	err := b.store.Delete(key)
	if err == nil || errors.Is(err, mygo.ErrSecretNotFound) {
		return nil
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return remote.ErrSecretStoreUnavailable
	}
	return err
}

// newCompanion builds the controller and the view on the chosen theme and
// tab, with the platform secure store behind the credential store.
func newCompanion(opts options, logger *log.Logger) (*companion, error) {
	return newCompanionWithSecrets(opts, logger, mygoSecretStore{})
}

// newCompanionWithSecrets is newCompanion over an injected secret store, which
// tests use to stay off the platform keychain.
func newCompanionWithSecrets(opts options, logger *log.Logger, store secretStore) (*companion, error) {
	palette, ok := builtinPalette(opts.theme)
	if !ok {
		return nil, fmt.Errorf("unknown theme %q", opts.theme)
	}
	theme, err := app.NewTheme(palette)
	if err != nil {
		return nil, err
	}
	c := &companion{
		opts:    opts,
		logf:    logger.Printf,
		ctl:     app.NewController(theme, nil),
		storage: remote.NewSecureTokenStorage(secretBackend{store: store}, credentialKey),
		secrets: store,
	}
	c.model, err = mobileui.NewModel(c.ctl, mobileui.Options{
		GenUI:          c,
		Connect:        c.connect,
		SelectSession:  c.selectSession,
		Answer:         c.answer,
		Stop:           c.stopSession,
		CreateSession:  c.createSession,
		AgentOptions:   c.agentOptions,
		SendMessage:    c.sendMessage,
		Steer:          c.steer,
		ListFiles:      c.listFiles,
		ReadFile:       c.readFile,
		StartTerminal:  c.startTerminal,
		WriteTerminal:  c.writeTerminal,
		ResizeTerminal: c.resizeTerminal,
		CloseTerminal:  c.closeTerminal,
	})
	if err != nil {
		return nil, err
	}
	c.model.SetPairingPolicy(remote.Policy{AllowInsecureLoopback: opts.allowLoopback})
	if opts.tab != "" {
		if err := c.model.SelectTab(app.Tab(opts.tab)); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// connect pairs with a broker and starts its stream, replacing any earlier
// session. A one-time code pairs first and saves the issued credential in the
// platform secure store; without a code the stored credential is loaded.
// Nothing is connected when the pairing does not validate.
func (c *companion) connect(req mobileui.PairRequest) error {
	s, err := session.New(c.ctl, session.Config{
		Endpoint:   req.Endpoint,
		Policy:     remote.Policy{AllowInsecureLoopback: c.opts.allowLoopback},
		Code:       req.Code,
		DeviceName: req.DeviceName,
		Tokens:     c.storage,
	}, c.sessionHooks())
	if err != nil {
		return err
	}
	if strings.TrimSpace(req.Code) != "" && !c.storage.Persistent() {
		c.logf("the platform secure store is unavailable: the pairing is kept in memory only")
		c.model.SetNotice(secureStoreUnavailableNotice)
	}
	c.saveSettings(req.Endpoint, req.DeviceName)
	c.model.SetPairingDefaults(req.Endpoint, req.DeviceName)
	c.stop()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.mu.Lock()
	c.current, c.cancel, c.done = s, cancel, done
	c.mu.Unlock()
	go func() {
		defer close(done)
		err := s.Run(ctx)
		switch {
		case err == nil:
		case errors.Is(err, session.ErrNeedsPairing):
			c.logf("the broker refused this phone's pairing: %v", err)
		default:
			c.logf("session ended: %v", err)
			c.model.SetNotice(connectionFailedNotice)
			c.model.SetLink(mobileui.LinkState{Label: "Offline"})
		}
	}()
	return nil
}

// sessionHooks are the callbacks of one broker session. The operator reads a
// line the screen can offer; the error text of the broker and of the session
// stays in the log of the companion.
func (c *companion) sessionHooks() session.Hooks {
	return session.Hooks{
		OnApplied: func() {
			// The theme of the computer is one of the read models of the
			// session, so the view repaints with the palette it reported.
			c.model.SyncTheme()
			c.model.Changed()
		},
		OnApplyError: func(event client.Event, err error) {
			c.logf("skipped %s event: %v", event.Type, err)
			c.model.SetNotice(streamUpdateSkippedNotice)
		},
		OnSnapshot: func(snapshot protocol.GenUISnapshot) {
			c.model.Changed()
			c.logf("genui snapshot of boot %s at seq %d carries %d artifacts", snapshot.BootID, snapshot.LastSeq, len(snapshot.Artifacts))
		},
		OnSnapshotError: func(err error) {
			c.logf("genui snapshot failed: %v", err)
			c.model.SetNotice(genuiSnapshotFailedNotice)
		},
		OnUnauthorized: func(err error) {
			c.logf("the broker refused this phone's pairing credential: %v", err)
			c.model.SetLink(mobileui.LinkState{Label: "Needs pairing"})
			c.model.SetNotice(needsPairingNotice)
		},
		OnConnected: func() {
			c.model.SetLink(mobileui.LinkState{Label: "Connected", Online: true})
			c.model.Changed()
		},
		OnReconnecting: func() {
			c.model.SetLink(mobileui.LinkState{Label: "Reconnecting"})
		},
		OnReconnected: func() {
			c.model.SetLink(mobileui.LinkState{Label: "Connected", Online: true})
			c.model.Changed()
		},
		OnDisconnected: func(err error) {
			if err != nil {
				c.logf("the broker stream ended: %v", err)
			}
			c.model.SetLink(mobileui.LinkState{Label: "Offline"})
		},
		OnProtocolMismatch: func(daemon string) {
			c.logf("the broker speaks protocol %s, this companion speaks %s", daemon, protocol.Version)
			c.model.SetNotice(protocolMismatchNotice(daemon))
		},
	}
}

// protocolMismatchNotice names both protocol versions, so the operator knows
// which of the two sides to update.
func protocolMismatchNotice(daemon string) string {
	return fmt.Sprintf("This computer speaks protocol %s, this companion speaks %s. Update the companion or honeycombd.", daemon, protocol.Version)
}

// storedSettings is the broker address and device name saved beside the
// device credential in the platform secure store. It never holds the
// credential itself.
type storedSettings struct {
	Endpoint   string `json:"endpoint"`
	DeviceName string `json:"deviceName"`
}

// loadSettings reads the saved broker address and device name. A missing or
// unreadable entry reports ok false; the platform keychain is only ever read
// through the injected store.
func (c *companion) loadSettings() (storedSettings, bool) {
	raw, ok, err := (secretBackend{store: c.secrets}).Get(settingsKey)
	if err != nil {
		if !errors.Is(err, remote.ErrSecretStoreUnavailable) {
			c.logf("read the saved broker settings: %v", err)
		}
		return storedSettings{}, false
	}
	if !ok {
		return storedSettings{}, false
	}
	var settings storedSettings
	if err := json.Unmarshal(raw, &settings); err != nil {
		c.logf("read the saved broker settings: %v", err)
		return storedSettings{}, false
	}
	settings.Endpoint = strings.TrimSpace(settings.Endpoint)
	settings.DeviceName = strings.TrimSpace(settings.DeviceName)
	if settings.Endpoint == "" {
		return storedSettings{}, false
	}
	return settings, true
}

// saveSettings keeps the broker address and device name beside the device
// credential, so the next launch can reconnect without asking for them again.
func (c *companion) saveSettings(endpoint, deviceName string) {
	endpoint = strings.TrimSpace(endpoint)
	deviceName = strings.TrimSpace(deviceName)
	if endpoint == "" {
		return
	}
	raw, err := json.Marshal(storedSettings{Endpoint: endpoint, DeviceName: deviceName})
	if err != nil {
		c.logf("save the broker settings: %v", err)
		return
	}
	if err := (secretBackend{store: c.secrets}).Set(settingsKey, raw); err != nil {
		if errors.Is(err, remote.ErrSecretStoreUnavailable) {
			return
		}
		c.logf("save the broker settings: %v", err)
	}
}

// restoreStored prefills the pairing sheet with the saved broker address and
// device name, and reconnects with the stored credential when there is one.
// The credential is left to the session, which clears only the credential when
// the broker refuses it; the address and device name stay for pairing again.
func (c *companion) restoreStored() {
	settings, ok := c.loadSettings()
	// A browser companion was served by the daemon it talks to, so the pairing
	// sheet offers that origin instead of an empty address.
	endpoint := defaultEndpoint()
	deviceName := c.opts.deviceName
	if ok {
		endpoint = settings.Endpoint
		if settings.DeviceName != "" {
			deviceName = settings.DeviceName
		}
	}
	c.model.SetPairingDefaults(endpoint, deviceName)
	if endpoint == "" {
		return
	}
	if _, err := c.storage.Load(); err != nil {
		if !errors.Is(err, remote.ErrMissingToken) {
			c.logf("read the stored pairing credential: %v", err)
		}
		return
	}
	if err := c.connect(mobileui.PairRequest{Endpoint: endpoint, DeviceName: deviceName}); err != nil {
		c.logf("reconnect to the saved broker failed: %v", err)
	}
}

// stop ends the current session, if any, and waits for its stream to close.
func (c *companion) stop() {
	c.mu.Lock()
	cancel, done := c.cancel, c.done
	c.current, c.cancel, c.done = nil, nil, nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// currentSession returns the running broker session, or nil before pairing.
func (c *companion) currentSession() *session.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

// selectSession opens one agent session through the current broker session.
func (c *companion) selectSession(ctx context.Context, sessionID string) error {
	s := c.currentSession()
	if s == nil {
		return errNotPaired
	}
	return s.Select(ctx, sessionID)
}

// answer sends one answer to a permission question of an agent.
func (c *companion) answer(ctx context.Context, req app.AnswerRequest) error {
	s := c.currentSession()
	if s == nil {
		return errNotPaired
	}
	return s.Answer(ctx, req)
}

// stopSession asks the broker to stop the running turn of one session.
func (c *companion) stopSession(ctx context.Context, req app.StopRequest) error {
	s := c.currentSession()
	if s == nil {
		return errNotPaired
	}
	return s.Stop(ctx, req)
}

// createSession opens a new agent session in a registered project of the
// broker and hands it back as the broker stored it, which is what the sheet
// then shows.
func (c *companion) createSession(ctx context.Context, req app.CreateRequest) (client.Session, error) {
	s := c.currentSession()
	if s == nil {
		return client.Session{}, errNotPaired
	}
	return s.CreateSession(ctx, req)
}

// agentOptions asks the broker which models and which reasoning effort an
// agent offers in a project, for the new session page.
func (c *companion) agentOptions(ctx context.Context, req app.SessionOptionsRequest) ([]app.SessionOption, error) {
	s := c.currentSession()
	if s == nil {
		return nil, errNotPaired
	}
	return s.AgentOptions(ctx, req)
}

// steer hands one steering message to the running turn of a session, without
// ending the turn.
func (c *companion) steer(ctx context.Context, req app.SteerRequest) error {
	s := c.currentSession()
	if s == nil {
		return errNotPaired
	}
	return s.Steer(ctx, req)
}

// sendMessage posts one plain text message of the operator to a session. The
// reply of the agent reaches the phone on the event stream of the same
// session.
func (c *companion) sendMessage(ctx context.Context, req app.SendRequest) error {
	s := c.currentSession()
	if s == nil {
		return errNotPaired
	}
	return s.SendMessage(ctx, req)
}

func (c *companion) listFiles(ctx context.Context, projectID string) (client.ProjectFilesResult, error) {
	if s := c.currentSession(); s != nil {
		return s.ListProjectFiles(ctx, projectID)
	}
	return client.ProjectFilesResult{}, errNotPaired
}

func (c *companion) readFile(ctx context.Context, projectID, path string) (client.ProjectFileContent, error) {
	if s := c.currentSession(); s != nil {
		return s.ReadProjectFile(ctx, projectID, path)
	}
	return client.ProjectFileContent{}, errNotPaired
}

func (c *companion) startTerminal(ctx context.Context, projectID string, cols, rows uint16) error {
	if s := c.currentSession(); s != nil {
		return s.StartTerminal(ctx, projectID, cols, rows)
	}
	return errNotPaired
}

func (c *companion) writeTerminal(ctx context.Context, data []byte) error {
	if s := c.currentSession(); s != nil {
		return s.WriteTerminal(ctx, data)
	}
	return errNotPaired
}

func (c *companion) resizeTerminal(ctx context.Context, cols, rows uint16) error {
	if s := c.currentSession(); s != nil {
		return s.ResizeTerminal(ctx, cols, rows)
	}
	return errNotPaired
}

func (c *companion) closeTerminal(ctx context.Context) error {
	if s := c.currentSession(); s != nil {
		return s.CloseTerminal(ctx)
	}
	return errNotPaired
}

// DispatchGenUIAction answers a GenUI action raised from a decision card. The
// action travels to honeycombd over the paired device's own credential, and the
// broker records the identity it authenticated (device:<id>) as the actor, so
// the phone decides a card in its own name. A phone that is not paired has
// nothing to send the action through, which the view explains and rolls back.
func (c *companion) DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	s := c.currentSession()
	if s == nil {
		return protocol.UIActionAck{}, fmt.Errorf("%w: %s", genui.ErrNotAuthorised, errNotPaired)
	}
	return s.DispatchGenUIAction(ctx, event)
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
	// Coming back to the foreground wakes the stream out of its reconnect
	// backoff at once instead of waiting out a long delay.
	offResume := mygo.Power.OnResume(func() {
		if s := c.currentSession(); s != nil {
			s.RetryNow()
		}
	})
	defer offResume()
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

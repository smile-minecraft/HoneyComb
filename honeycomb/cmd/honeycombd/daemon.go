// Package main assembles and serves one honeycombd daemon: the HiveWork-backed
// runtime, the JSON-RPC gateway, the PTY manager, the plugin host and the
// optional bot gateway, all reachable over a local unix socket.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/bot"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/debugprof"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/embeddedbee"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/execgate"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/genui"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mcphttp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins"
	hpty "github.com/smile-minecraft/HoneyComb/honeycomb/internal/pty"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/runtime"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/secretstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworktree"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	bee "github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// Errors the daemon reports.
var (
	// ErrDaemonClosed reports a call on a daemon that was already closed.
	ErrDaemonClosed = errors.New("honeycombd: daemon is closed")
	// ErrAlreadyRunning reports a second Start of the same daemon.
	ErrAlreadyRunning = errors.New("honeycombd: daemon is already serving")
)

// Config configures one honeycombd daemon. Every zero value selects a
// documented default inside the data directory.
type Config struct {
	// Managed tells clients that a desktop shell started the daemon and ends it.
	Managed bool
	// DataDir holds settings.json, the HiveWork database, the plugin root and
	// the default unix socket. Required.
	DataDir string
	// SocketPath is the unix socket to listen on. Empty selects
	// DataDir/honeycombd.sock.
	SocketPath string
	// Address opts into a second, authenticated loopback TCP listener.
	// Wildcard and public addresses are refused by gateway.ValidateListenAddr.
	Address string
	// DBPath is the HiveWork database file. Empty selects DataDir/honeycomb.db.
	DBPath string
	// WebDir is the directory of the companion web bundle the authenticated
	// listener serves on its own origin, so a phone opens one address and
	// reaches both the page and the API. Empty selects DataDir/web when it
	// holds an index.html, which is where a built bundle is dropped.
	WebDir string
	// Version is the build version system.health reports.
	Version string
	// Now reports the current time. Nil selects time.Now.
	Now func() time.Time
	// Bot is the optional bot gateway. Nil keeps the daemon bot-free, which is
	// the default: a daemon without bot tokens starts fully offline.
	Bot *bot.Gateway
	// DefaultAgent is the coding agent of a session that names none: an agent
	// id, AgentAuto for the first installed one, or AgentNone. Empty selects
	// AgentNone, so embedding a daemon never starts a program by surprise; the
	// command line asks for AgentAuto.
	DefaultAgent string
	// EventBuffer sizes the runtime event subscription. Zero selects 256.
	EventBuffer int
	// Log receives the daemon's structured warning lines, such as a GenUI
	// ownership index conflict the runtime worked around. Nil selects os.Stderr,
	// so an operator running the daemon on a terminal still sees them.
	Log io.Writer
	// SecretStore overrides how the daemon opens its credential store. Nil uses
	// the operating system keyring with a 0600 key file fallback inside DataDir.
	SecretStore *secretstore.Options
	// DebugProfileSocket opts into the on-demand pprof listener on this unix
	// domain socket path. Empty keeps the profiler off, which is the default:
	// nothing listens, no socket file is created and the profiling surface of
	// the process stays closed. A TCP address, a URL, an empty path and a
	// relative path are refused by debugprof.ValidateSocketPath.
	DebugProfileSocket string
}

// defaultEventBuffer is how many runtime events the daemon buffers before the
// sink starts counting drops.
const defaultEventBuffer = 256

// requestHeaderTimeout bounds how long a client may take to send its headers.
const requestHeaderTimeout = 10 * time.Second

// normalized fills the defaults of cfg and rejects a config without a data
// directory.
func (c Config) normalized() (Config, error) {
	if strings.TrimSpace(c.DataDir) == "" {
		return Config{}, errors.New("honeycombd: a data directory is required")
	}
	dataDir, err := filepath.Abs(c.DataDir)
	if err != nil {
		return Config{}, fmt.Errorf("honeycombd: resolve data directory: %w", err)
	}
	c.DataDir = dataDir
	if strings.TrimSpace(c.SocketPath) == "" {
		c.SocketPath = filepath.Join(dataDir, socketFileName)
	} else {
		socketPath, err := filepath.Abs(c.SocketPath)
		if err != nil {
			return Config{}, fmt.Errorf("honeycombd: resolve socket path: %w", err)
		}
		c.SocketPath = socketPath
	}
	if strings.TrimSpace(c.DBPath) == "" {
		c.DBPath = filepath.Join(dataDir, databaseFileName)
	} else {
		dbPath, err := filepath.Abs(c.DBPath)
		if err != nil {
			return Config{}, fmt.Errorf("honeycombd: resolve database path: %w", err)
		}
		c.DBPath = dbPath
	}
	if strings.TrimSpace(c.WebDir) == "" {
		// A bundle dropped into the data directory is served without a flag,
		// and a data directory without one serves no page at all.
		if candidate := filepath.Join(dataDir, webDirName); webBundlePresent(candidate) {
			c.WebDir = candidate
		}
	} else {
		webDir, err := filepath.Abs(c.WebDir)
		if err != nil {
			return Config{}, fmt.Errorf("honeycombd: resolve web directory: %w", err)
		}
		c.WebDir = webDir
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.DefaultAgent = strings.TrimSpace(c.DefaultAgent); c.DefaultAgent == "" {
		c.DefaultAgent = AgentNone
	}
	if strings.TrimSpace(c.Version) == "" {
		c.Version = "dev"
	}
	if c.EventBuffer <= 0 {
		c.EventBuffer = defaultEventBuffer
	}
	if c.Log == nil {
		c.Log = os.Stderr
	}
	if socket := strings.TrimSpace(c.DebugProfileSocket); socket != "" {
		// The profiling socket is a local unix domain socket and never a TCP
		// listener, so an address of another shape is refused before anything
		// binds.
		if err := debugprof.ValidateSocketPath(socket); err != nil {
			return Config{}, fmt.Errorf("honeycombd: -debug-profile-socket: %w", err)
		}
		abs, err := filepath.Abs(socket)
		if err != nil {
			return Config{}, fmt.Errorf("honeycombd: resolve debug profile socket: %w", err)
		}
		c.DebugProfileSocket = abs
	} else {
		c.DebugProfileSocket = ""
	}
	return c, nil
}

// Daemon is one honeycombd process. The two gateway servers share the event
// log, the read model store and the pairing manager, and differ only in who may
// call what: the unix socket is the trusted local control plane, while the
// optional TCP listener demands a device token and serves the read-only subset.
type Daemon struct {
	cfg Config
	now func() time.Time

	settings *settingsStore
	secrets  *secretstore.Store
	// capabilities owns capabilities.json: the MCP servers the daemon runs for
	// its agents, the skill folders it indexes and the policy that narrows both.
	// Its credentials live in secrets, never in the file.
	capabilities *capabilitiesStore
	sessions     *sessionStore
	// botStore owns bots.json and the isolated workspace of every native bot the
	// person created. The daemon seeds none of them, so an empty list is the
	// state of a data directory no person ever asked a bot to work in.
	botStore *botStore
	// botEscalations owns bot_escalations.json: the requests the bots of this
	// computer raised for a person to answer. It seeds none either.
	botEscalations *botEscalationStore
	notifications  *notificationFeed
	events         *gateway.MemoryEventSource
	readModels     *gateway.ReadModelStore
	pairing        *gateway.PairingManager
	pty            *hpty.Manager
	plugins        *plugins.Host
	rt             *runtime.Runtime
	bots           *bot.Gateway
	acp            *acpState
	// agents runs the coding agent of every session. Nil keeps sessions plain
	// transcripts.
	agents *agentsession.Manager
	// dispatch lets the agent of one session hand work to another agent.
	dispatch *dispatcher
	// hexMap rebuilds the hex map projection of a project off the path that
	// changed it.
	hexMap *hexMapSyncer
	// agentOptions remembers what the agents let the user pick.
	agentOptions agentOptionsMemory
	// accounts holds the added accounts of the coding agents: one name, one
	// settings folder, and no credential of HoneyComb's own.
	accounts *agentAccounts
	// accountGate makes removing an account from that list and adding a session
	// that names it take turns, so a removal sees every session added before it
	// and an addition sees the account gone once the removal took it.
	accountGate sync.Mutex

	// genui is the presentation runtime of this boot: its store lives in the
	// genui/ directory of the data directory, it publishes into the event log and
	// routes every action through genuiRouter.
	genui       *genui.Runtime
	genuiRouter *orchestrator.SessionActionRouter
	// intellect is the rule-first Intellect UI context bridge of this boot: it
	// builds one Observation per tick, evaluates the engine and publishes the
	// directives on the gateway event log. Its implementation lives in
	// intellect.go and intellect_observe.go.
	intellect *intellectBridge
	// log receives the daemon's structured warning lines and conflictsLogged
	// counts the index conflicts already reported, so a second look never
	// repeats a line an operator has read. Every GenUI handler reports on its own
	// connection, so logMu covers both the counter and the writes.
	log io.Writer
	// logger writes the log file of the data directory, which a user can pass on
	// with a problem report. See daemonlog for what may be written to it.
	logger          *slog.Logger
	logFile         io.Closer
	logMu           sync.Mutex
	conflictsLogged int
	// firewall and virtualMCP are the capability broker pieces the runtime
	// carries, so the GenUI presentation tools are reachable through the same
	// virtual MCP server as every other capability.
	firewall   *capbroker.Firewall
	virtualMCP *capbroker.VirtualMCP
	// skillCompiler is the one compiler the virtual MCP serves
	// honeycomb_skill_load from. A skill the daemon writes or removes through
	// skill.upsert and skill.remove reloads it, so a new skill is loadable
	// without a restart.
	skillCompiler *capbroker.SkillCompiler
	// mergeTrain is the one merge train of this computer: the queue every Lead
	// agent enqueues its reviewed pull requests into, the policy it runs with and
	// the cleanup of the working copies of the tasks whose pull requests landed.
	mergeTrain *mergeTrainService
	// mcpHTTP is the loopback HTTP server the virtual MCP is served on while the
	// resource budget prefers HTTP: one shared endpoint for every agent of this
	// machine instead of one bridge process per session. Nil while it does not
	// serve.
	mcpHTTP *mcphttp.Server
	// execGate is the one gate every heavy build or test command of this machine
	// passes, so the verifications of a swarm queue instead of thrashing the same
	// cores.
	execGate *execgate.Gate
	// embeddedWorkBee is the WorkBee bridge that runs inside this process, so a
	// WorkBee worker costs no child process. Nil while WorkBee runs outside or no
	// runtime opened.
	embeddedWorkBee *embeddedbee.Bridge
	// governor keeps this machine inside the resource budget of the data
	// directory: it retunes the broker and the gate and walks over what the
	// daemon holds every governorTick.
	governor *resourceGovernor
	// readOnlySessions remembers the sessions a swarm handed out for reading
	// alone, so the agent of one starts in a working copy it may not change.
	readOnlySessions sync.Map

	// connectors installs what drives agents that do not speak ACP.
	connectors *connectorInstalls
	// lookPath locates an ACP agent executable. The daemon looks for workbee
	// beside itself first, so the app launches the workbee it ships. Nil uses
	// exec.LookPath, so a test installs its own probe and never depends on the
	// host toolchain.
	lookPath func(string) (string, error)
	// httpClient performs subscription model discovery. Nil uses a bounded
	// default client, so a test injects its own transport.
	httpClient *http.Client

	local  *gateway.Server
	remote *gateway.Server

	localHTTP *http.Server
	localLn   net.Listener

	// remoteHTTP and remoteLn are the listener of paired devices, which
	// remoteGateway.set replaces while the daemon runs, so remoteMu guards both
	// of them together with remoteManagedByFlag, which says whether the -addr
	// flag of this boot owns the address. remoteSwitch makes one switch run at a
	// time, so a second call never binds what the first one is about to serve.
	remoteMu            sync.Mutex
	remoteHTTP          *http.Server
	remoteLn            net.Listener
	remoteManagedByFlag bool
	remoteSwitch        sync.Mutex
	// closing is set the moment Close begins, so a switch already on its way
	// binds no listener the close would never stop.
	closing atomic.Bool

	bridgeCancel context.CancelFunc
	errs         chan error
	// stopAsked closes when a client asked the daemon to end.
	stopAsked chan struct{}
	stopOnce  sync.Once

	mu        sync.Mutex
	started   bool
	closed    bool
	startedAt time.Time
	// badgeMu makes one step of counting the unread and storing the count.
	badgeMu sync.Mutex

	// attachmentMu serialises every change to the stored images of the
	// transcripts: storing the images of a send together with the message that
	// names them, removing what a send that failed stored, reading one back and
	// deleting a session's folder. See storeMessage.
	attachmentMu sync.Mutex

	// lock is the hold this daemon took on its data directory in New and gives up
	// in Close, so a second daemon in the same directory is refused before it
	// opens the settings, the database or the plugin root.
	lock *dataDirLock

	// worktreeGit makes and deletes the working copies of sessions. A test
	// replaces it to drive a computer without git.
	worktreeGit sessionworktree.Git

	// deleting holds the id of every session that is being deleted, so a second
	// call for it does not run into the first. The value is true from the moment
	// its agent is stopped; before that the user may still be asked and decline.
	deleting sync.Map

	// ptyMu guards ptySessions, which remembers the session each terminal of
	// pty.start belongs to, so deleting a session closes its terminals before
	// their working copy is removed.
	ptyMu       sync.Mutex
	ptySessions map[string]string

	// remotePTYs is guarded by the same lock and remembers which paired device
	// started which terminal, so only that device reaches the stream of the
	// terminal and only it may close it.
	remotePTYs map[string]string

	// debugProfile is the on-demand pprof socket of this boot. Nil keeps the
	// profiler off, which is the default: a daemon started without the flag
	// listens on no profiling socket and creates no socket file. See
	// debug_pprof.go.
	debugProfile *debugprof.Server
}

// New validates cfg, claims its data directory and builds a daemon that is not
// serving yet. One data directory belongs to one daemon, so the lock is taken
// before anything inside it is read or written; the runtime itself opens in
// Start.
func New(cfg Config) (*Daemon, error) {
	normalized, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	// Only the owner gets into the data directory, so other accounts cannot
	// reach the socket or data files inside it. Not even the group may: on macOS
	// every account is in the group of the home directory. Windows ignores the mode; the
	// default data directory is %USERPROFILE%\.honeycomb, which inherits the
	// profile ACL granting access only to that user, SYSTEM and Administrators,
	// so other interactive users cannot connect to the socket and no explicit
	// DACL on the socket file is needed.
	if err := client.MakeDataDir(normalized.DataDir); err != nil {
		return nil, fmt.Errorf("honeycombd: create data directory: %w", err)
	}
	lock, err := acquireDataDirLock(normalized.DataDir)
	if err != nil {
		return nil, err
	}
	d, err := buildDaemon(normalized, lock)
	if err != nil {
		if releaseErr := lock.release(); releaseErr != nil {
			return nil, errors.Join(err, releaseErr)
		}
		return nil, err
	}
	return d, nil
}

// buildDaemon loads the persisted state of a claimed data directory, creates
// what is missing, and wires the gateway, the PTY manager and the plugin host.
func buildDaemon(normalized Config, lock *dataDirLock) (daemon *Daemon, err error) {
	logger, logFile := openLog(normalized)
	// Earlier versions let the group in. A file system without permissions is no
	// reason not to start.
	if err := os.Chmod(normalized.DataDir, dataDirMode); err != nil {
		logger.Warn("data directory not protected", daemonlog.ErrorKey, err)
	}
	defer func() {
		if err != nil {
			logger.Error("daemon not built", daemonlog.ErrorKey, err)
			_ = logFile.Close()
		}
	}()
	var secretOptions secretstore.Options
	if normalized.SecretStore != nil {
		secretOptions = *normalized.SecretStore
	}
	secrets, err := secretstore.Open(normalized.DataDir, secretOptions)
	if err != nil {
		return nil, err
	}
	settings, err := loadSettings(filepath.Join(normalized.DataDir, settingsFileName), withSecretStore(secrets))
	if err != nil {
		return nil, err
	}
	capabilities, err := loadCapabilities(filepath.Join(normalized.DataDir, capabilitiesFileName), withCapabilitiesSecretStore(secrets))
	if err != nil {
		return nil, err
	}
	sessions, err := loadSessions(filepath.Join(normalized.DataDir, sessionsFileName), normalized.Now)
	if err != nil {
		return nil, err
	}
	accounts, err := openAgentAccounts(normalized.DataDir, normalized.Now)
	if err != nil {
		return nil, err
	}
	// The bots and the escalations of this computer are read and never seeded: a
	// data directory without bots.json holds no bot, no bot workspace and no bot
	// session, and the first bot of a person comes from bot.create.
	bots, err := openBots(normalized.DataDir, normalized.Now)
	if err != nil {
		return nil, err
	}
	escalations, err := openBotEscalations(normalized.DataDir, normalized.Now)
	if err != nil {
		return nil, err
	}
	notifications, err := loadNotifications(filepath.Join(normalized.DataDir, notificationsFileName), normalized.Now)
	if err != nil {
		logger.Error("starting without the old notifications", daemonlog.ErrorKey, err)
	}
	host, err := plugins.NewHost(plugins.Options{
		UserRoot: filepath.Join(normalized.DataDir, pluginsDirName),
	})
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build plugin host: %w", err)
	}
	acpState, err := newACPState(settings.CustomAgents())
	if err != nil {
		return nil, err
	}

	pairing, err := gateway.NewPairingManagerWithOptions(gateway.PairingOptions{
		Now:   normalized.Now,
		Store: gateway.NewFileDeviceStore(filepath.Join(normalized.DataDir, devicesFileName)),
	})
	if err != nil {
		return nil, fmt.Errorf("honeycombd: open paired devices: %w", err)
	}

	d := &Daemon{
		cfg:            normalized,
		now:            normalized.Now,
		settings:       settings,
		secrets:        secrets,
		capabilities:   capabilities,
		sessions:       sessions,
		accounts:       accounts,
		botStore:       bots,
		botEscalations: escalations,
		notifications:  notifications,
		events:         gateway.NewMemoryEventSource(),
		readModels:     gateway.NewReadModelStore(),
		pairing:        pairing,
		pty:            hpty.NewManager(),
		plugins:        host,
		acp:            acpState,
		lookPath:       agentLookPath,
		log:            normalized.Log,
		logger:         logger,
		logFile:        logFile,
		errs:           make(chan error, 8),
		stopAsked:      make(chan struct{}),
		connectors:     newConnectorInstalls(),
		dispatch:       newDispatcher(),
		lock:           lock,
		// git runs out of process, never through a shell, and every call points
		// core.hooksPath at a folder that does not exist, so no hook of a project
		// runs while the daemon works on a copy.
		worktreeGit: sessionworktree.Git{
			Binary:  "git",
			NoHooks: filepath.Join(normalized.DataDir, worktreesDirName, noHooksDirName),
		},
		ptySessions: map[string]string{},
	}
	// The -addr flag owns the listener of paired devices for this whole boot, so
	// remoteGateway.set refuses to move it.
	d.remoteManagedByFlag = strings.TrimSpace(normalized.Address) != ""

	// A data directory that names a bot token gets a bot gateway; one that does
	// not stays bot-free, which is the offline default. An injected gateway wins,
	// so a test can drive adapters with offline transports.
	d.bots = normalized.Bot
	if d.bots == nil {
		built, err := buildBotGateway(settings.Bot(), bot.NewAuditLog(0), d.decisionRecorder())
		if err != nil {
			return nil, err
		}
		d.bots = built
	}

	// The GenUI runtime is built before the gateways so its methods can be
	// registered with them. Its action router resolves the supervision tree
	// lazily, because the runtime that owns it only opens in Start.
	supervisor := func() *orchestrator.Supervisor {
		rt := d.Runtime()
		if rt == nil {
			return nil
		}
		return rt.Supervisor()
	}
	d.genuiRouter = orchestrator.NewSessionActionRouter(orchestrator.SessionActionRouterConfig{
		Supervisor: supervisor,
		Publisher:  genuiPublisher{events: d.events},
		Audit:      d.recordGenUIAudit,
		Now:        normalized.Now,
	})
	// The ACP session mailboxes live in the supervision tree, and the tree only
	// opens with the runtime in Start, so the router mounts the mailbox registry
	// of the tree it already resolves lazily. A bot registers the mailbox of the
	// ACP session it opens and detaches it when that session ends; a message for
	// a session that holds no mailbox stays on the L1 bot path.
	// A Studio session with an agent of its own comes first; it is the one the
	// user sees working.
	if err := d.openAgentSessions(); err != nil {
		return nil, err
	}
	if d.agents != nil {
		d.genuiRouter.MountMailbox(orchestrator.JoinMailboxes(d.agents, orchestrator.NewSupervisorMailboxes(supervisor)))
	} else {
		d.genuiRouter.MountMailbox(orchestrator.NewSupervisorMailboxes(supervisor))
	}
	genuiRuntime, err := newGenUIRuntime(filepath.Join(normalized.DataDir, genuiDirName), normalized.Now, d.events, d.genuiRouter)
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build GenUI runtime: %w", err)
	}
	d.genui = genuiRuntime
	// The runtime repairs the ownership index while it opens, and skips any
	// artifact a session documents under another owner. Report every skip: a
	// silent repair would hide a store that keeps losing artifacts.
	d.logIndexConflicts()

	// A capabilities.toml of an earlier version is imported once, into the
	// unified store, so a person who configured servers there keeps them and
	// their credentials move into the encrypted store.
	if imported, err := d.capabilities.importLegacyTOMLIfAbsent(filepath.Join(normalized.DataDir, legacyCapabilitiesFileName)); err != nil {
		logger.Error("the old capabilities file was not imported", daemonlog.ErrorKey, err)
	} else if imported {
		logger.Info("imported the capabilities of an earlier version", "file", legacyCapabilitiesFileName)
	}

	// The capability broker carries the MCP servers of the unified store and the
	// GenUI presentation tools: the pool keeps one shared connection per server,
	// the firewall enforces the session policy of every call, and the compiler
	// indexes the configured skill folders next to the builtin ones, so a
	// presenting agent is told how to author a surface.
	//
	// The resource budget of this data directory is wired into both as they are
	// built: how long an upstream MCP connection may sit idle before it sleeps,
	// and how much of a tool result the broker forwards before it shortens it and
	// writes the rest of it into the spill folder inside the data directory. The
	// first call of this boot is therefore already held to the budget.
	budget := settings.resourceBudget()
	pool, err := capbroker.NewPool(capbroker.NewUpstreamLauncher(), nil,
		capbroker.WithIdleTTL(time.Duration(budget.UpstreamMCPIdleSeconds)*time.Second))
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build capability pool: %w", err)
	}
	firewall, err := capbroker.NewFirewall(pool, capbroker.WithMaxToolResultBytes(
		budget.MaxToolResultBytes, filepath.Join(normalized.DataDir, tmpDirName, capSpillDirName)))
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build capability firewall: %w", err)
	}
	// The broker-owned L1 bot tools read the projects of this computer and record
	// the plan draft a bot escalates. They are installed with the firewall, so a
	// bot session reaches them through the same bridge as every other capability
	// and the broker decides what a bot may see.
	if err := capbroker.RegisterBotTools(firewall, botToolBackend{d: d}); err != nil {
		return nil, fmt.Errorf("honeycombd: register the bot tools: %w", err)
	}
	// The merge train of this computer is shared by every Lead agent of a
	// project: the broker owns the identity and the authorization of a call and
	// the train lands what the broker resolved, so two leads never race on the
	// same base branch. The tools are installed with the firewall, so a Lead
	// session reaches them through the same bridge as every other capability.
	if err := capbroker.RegisterMergeTrainTools(firewall, mergeTrainBackend{d: d}); err != nil {
		return nil, fmt.Errorf("honeycombd: register the merge train tools: %w", err)
	}
	// honeycomb_checkpoint posts the one line a running dispatch reports while it
	// works. The daemon is the sink: the line joins the checkpoints of its
	// dispatch and is published to every screen that shows the run, so the tool
	// never writes the dispatch store itself.
	if err := capbroker.RegisterCheckpointTool(firewall, d); err != nil {
		return nil, fmt.Errorf("honeycombd: register the checkpoint tool: %w", err)
	}
	compiler := capbroker.NewSkillCompiler(d.capabilities.skillSources(), capbroker.WithBuiltinSkills(capbroker.DefaultBuiltinSkills()...))
	virtualMCP, err := capbroker.NewVirtualMCP(firewall, compiler, capbroker.WithVirtualMCPGenUI(genuiRuntime))
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build virtual MCP server: %w", err)
	}
	d.skillCompiler = compiler
	d.firewall = firewall
	// One merge train per daemon, over the queue file of this data directory.
	d.mergeTrain = newMergeTrainService(d)
	d.virtualMCP = virtualMCP
	// One gate for every heavy build or test command of this machine, and the
	// governor that owns the budget from here on: the pool and the firewall were
	// built with it, and it retunes them whenever the budget changes.
	d.execGate = execgate.New(budget.GlobalHeavyExecSlots)
	d.governor = newResourceGovernor(d)
	d.governor.apply(budget)

	local, err := gateway.NewServer(gateway.ServerConfig{
		Events:     d.events,
		Pairing:    d.pairing,
		ReadModels: d.readModels,
		PTY:        d.pty,
		// The local socket is the one the person at this computer reaches, and
		// one message carries its images inside session.send, so its body holds
		// a message at every image limit.
		MaxBodyBytes: localRPCBodyBytes,
		Log:          logger,
	})
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build local gateway: %w", err)
	}
	remote, err := gateway.NewServer(gateway.ServerConfig{
		Events:      d.events,
		Pairing:     d.pairing,
		ReadModels:  d.readModels,
		RequireAuth: true,
		// The companion web bundle is served beside the API on this listener:
		// it is the origin a phone opens, so the page, the RPC route and the
		// event stream share one origin and need no CORS.
		WebDir: d.cfg.WebDir,
		// The terminals of this listener are the ones a paired device started
		// itself, in a folder the daemon resolved for it. The terminals of the
		// person at this computer stay on the local socket and do not exist
		// here.
		PTY: remotePTYProvider{d: d},
		//
		// A paired device is held to the explicit allow-list of what it may
		// do: read, answer a question the agent asked, stop its turn, and drive
		// a terminal it started itself.
		AllowedMethods: client.RemotePairedDeviceMethods(),
		// MaxBodyBytes stays unset: a paired device posts at most the default
		// megabyte, and sends no attachments at all.
		Log: logger,
	})
	if err != nil {
		return nil, fmt.Errorf("honeycombd: build authenticated gateway: %w", err)
	}
	d.local = local
	d.remote = remote
	// The moment a device is revoked, the terminals it started close with it: a
	// shell of this computer nobody may reach is worth nothing.
	d.pairing.AddRevokeListener(d.closeRemoteTerminals)
	d.intellect = newIntellectBridge(d)
	if err := d.registerMethods(); err != nil {
		return nil, err
	}
	if err := d.registerCapMethods(); err != nil {
		return nil, err
	}
	// The hex map of a project is rebuilt off the path that changed it, so a
	// burst of changes folds into one rebuild and the caller never waits. It
	// starts last, once nothing that could fail is left between here and an
	// answer.
	d.hexMap = newHexMapSyncer(d.rebuildProjectHexMap)
	return d, nil
}

// devicesFileName holds the paired devices of the remote gateway. Only the
// SHA-256 of every device token is kept, in a file only the owner may read.
const devicesFileName = "devices.json"

// SocketPath reports the unix socket the daemon serves on.
func (d *Daemon) SocketPath() string { return d.cfg.SocketPath }

// WorktreeRoot reports the directory the supervision tree derives a task
// worktree below. It lives inside the data directory, so an isolated checkout
// never lands on the system disk.
func (d *Daemon) WorktreeRoot() string {
	return filepath.Join(d.cfg.DataDir, worktreesDirName)
}

// ACPIsolationTempDir reports the temp root of the ACP clients this daemon
// starts. It lives inside the data directory, so the isolated MCP configuration
// of a provider CLI never lands in os.TempDir().
func (d *Daemon) ACPIsolationTempDir() string {
	return filepath.Join(d.cfg.DataDir, tmpDirName)
}

// Address reports the optional loopback TCP address the daemon serves on. It
// is the address that is bound right now, which is empty while the listener of
// paired devices is switched off.
func (d *Daemon) Address() string {
	d.remoteMu.Lock()
	defer d.remoteMu.Unlock()
	if d.remoteLn != nil {
		return d.remoteLn.Addr().String()
	}
	return d.cfg.Address
}

// Errors reports the serving failures of the gateway listeners. A listener
// that stops while the daemon still runs sends one error.
func (d *Daemon) Errors() <-chan error { return d.errs }

// StopAsked closes when a trusted client asked the daemon to end. The owner of
// the daemon then calls Close.
func (d *Daemon) StopAsked() <-chan struct{} { return d.stopAsked }

// Start opens the runtime, seeds the read models, starts the bot gateway when
// one is configured, and begins serving the local unix socket plus the optional
// authenticated TCP listener. A failure closes everything already started.
func (d *Daemon) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return ErrDaemonClosed
	}
	if d.started {
		d.mu.Unlock()
		return ErrAlreadyRunning
	}
	d.started = true
	d.startedAt = d.now().UTC()
	d.mu.Unlock()

	fail := func(err error) error {
		d.logger.Error("daemon not started", daemonlog.ErrorKey, err)
		if closeErr := d.Close(context.WithoutCancel(ctx)); closeErr != nil {
			return errors.Join(err, closeErr)
		}
		return err
	}

	if err := client.CheckSocketPathLength(d.cfg.SocketPath); err != nil {
		return fail(err)
	}

	// The two-pool concurrency quota of the stored settings is the one this
	// boot enforces, so a wave is held to what the person set and never to the
	// defaults of the protocol alone.
	if err := d.applySwarmQuota(); err != nil {
		return fail(err)
	}
	// The badge is what the desktop shell reads first, so it is seeded before
	// anything can serve it.
	if _, err := d.syncBadge(); err != nil {
		return fail(fmt.Errorf("honeycombd: seed the notification badge: %w", err))
	}

	if _, err := d.plugins.LoadAll(ctx); err != nil {
		return fail(fmt.Errorf("honeycombd: discover plugins: %w", err))
	}

	brokerDir := filepath.Join(d.cfg.DataDir, brokerDirName)
	if err := os.MkdirAll(brokerDir, 0o750); err != nil {
		return fail(fmt.Errorf("honeycombd: create the broker directory: %w", err))
	}
	// The task worktrees and the ACP isolation temp root live inside the data
	// directory. Both are prepared before the runtime opens, so neither the
	// supervision tree nor an ACP client has a reason to fall back to the system
	// disk, and the temp root is swept of the leftovers of an earlier boot.
	if err := os.MkdirAll(d.WorktreeRoot(), 0o750); err != nil {
		return fail(fmt.Errorf("honeycombd: create the worktree directory: %w", err))
	}
	if err := acp.PrepareIsolationTempRoot(d.ACPIsolationTempDir(), acp.IsolationTempRetention, d.now()); err != nil {
		return fail(fmt.Errorf("honeycombd: create the ACP isolation temp root: %w", err))
	}
	// The MCP servers of the unified store are loaded before anything can call
	// them. A store that names a server the broker refuses leaves the pool
	// empty, so a broken file never widens what an agent may reach.
	if err := d.reconcileCapabilities(); err != nil {
		d.logger.Error("capability servers not loaded", daemonlog.ErrorKey, err)
	}
	rt, err := runtime.Open(ctx, runtime.Config{
		DBPath:        d.cfg.DBPath,
		DataDir:       brokerDir,
		Now:           d.now,
		Firewall:      d.firewall,
		VirtualMCP:    d.virtualMCP,
		Supervisor:    runtime.SupervisorConfig{WorktreeRoot: d.WorktreeRoot()},
		BrokerBuilder: d.newWorkBeeBroker,
	})
	if err != nil {
		return fail(fmt.Errorf("honeycombd: open the runtime: %w", err))
	}
	d.rt = rt
	// The HiveWork engine belongs to the runtime that just opened, so the
	// adapter that serves the broker-owned hivework_* tools is installed here:
	// a conversation then reaches real work items through the capability bridge
	// instead of the stub descriptions the broker ships without an engine.
	if err := d.wireHiveWorkEngine(rt); err != nil {
		return fail(err)
	}
	// The verification tool, the loopback virtual MCP and the WorkBee bridge that
	// runs inside this process need the runtime that just opened, so they are
	// wired here, before any listener serves.
	if err := d.wireResourceGovernor(rt); err != nil {
		return fail(err)
	}
	if err := d.startEventBridge(rt); err != nil {
		return fail(err)
	}
	// Every registered project has its hex map stored before the listeners
	// serve, so a shell that reads the map first already finds one.
	d.seedProjectHexMaps(ctx)
	// The merge train runs over the repository of this computer and is opened
	// here, once the engine that knows the projects is open and before any
	// listener serves.
	if d.mergeTrain != nil {
		d.mergeTrain.start(ctx)
	}
	if d.intellect != nil {
		d.intellect.Start()
	}
	// Conflicting entries the GenUI runtime found while a session document was
	// loaded during this boot are reported here; the ones already logged while
	// the daemon was built are not repeated.
	d.logIndexConflicts()

	if d.bots != nil {
		if err := d.bots.Start(ctx); err != nil {
			return fail(fmt.Errorf("honeycombd: start the bot gateway: %w", err))
		}
	}

	// A bad TCP address is refused before the unix socket exists, so a rejected
	// config never leaves a half-served daemon behind.
	if addr := strings.TrimSpace(d.cfg.Address); addr != "" {
		if err := gateway.ValidateListenAddr(gateway.ListenConfig{Addr: addr}); err != nil {
			return fail(fmt.Errorf("honeycombd: %w", err))
		}
	}

	localLn, err := gateway.ListenLocal(gateway.ListenConfig{Addr: "unix://" + d.cfg.SocketPath})
	if err != nil {
		return fail(fmt.Errorf("honeycombd: listen on %s: %w", d.cfg.SocketPath, err))
	}
	d.mu.Lock()
	d.localLn = localLn
	d.mu.Unlock()
	d.localHTTP = d.httpServer(d.local.Handler())
	go d.serve("local", d.localHTTP, localLn)

	// The profiling socket is off unless the boot asked for it, so this is a
	// no-op without the flag. When it is on, it serves the pprof endpoints on
	// a unix domain socket of its own and never on the gateway listener.
	if err := d.startDebugProfile(); err != nil {
		return fail(err)
	}

	// The listener of paired devices is the one the -addr flag named, or the one
	// the stored setting names. A stored address the gateway refuses, or one
	// another program holds, is reported and left alone: the person at this
	// computer still reaches the local socket and can switch the listener from
	// there.
	if addr := strings.TrimSpace(d.cfg.Address); addr != "" {
		if err := d.bindRemoteListener(addr); err != nil {
			return fail(err)
		}
	} else if stored := d.settings.RemoteGateway(); stored.Enabled {
		if err := validateRemoteGatewayAddr(stored.Address); err != nil {
			d.logger.Error("remote listener not started", "address", stored.Address, daemonlog.ErrorKey, err)
		} else if err := d.bindRemoteListener(stored.Address); err != nil {
			d.logger.Error("remote listener not started", "address", stored.Address, daemonlog.ErrorKey, err)
		}
	}
	d.logger.Info("daemon started", "version", d.cfg.Version, "pid", os.Getpid(),
		"os", goruntime.GOOS, "arch", goruntime.GOARCH, "socket", d.cfg.SocketPath, "address", d.Address())
	return nil
}

// wireHiveWorkEngine connects the HiveWork engine of the runtime that just
// opened to the capability broker, so the broker-owned hivework_* tools of a
// session answer from real work items.
//
// The firewall is built while the daemon is built and the engine belongs to the
// runtime that opens later, so the adapter is installed here instead of being
// passed to NewFirewall: RegisterHiveWorkAdapter is the same installation
// WithHiveWorkEngine and WithVirtualMCPHiveWork perform at construction time.
func (d *Daemon) wireHiveWorkEngine(rt *runtime.Runtime) error {
	if d.firewall == nil || rt == nil {
		return nil
	}
	hive := rt.Engine()
	if hive == nil {
		return nil
	}
	if err := d.firewall.RegisterHiveWorkAdapter(capbroker.NewHiveWorkHandlers(hive)); err != nil {
		return fmt.Errorf("honeycombd: connect the HiveWork engine to the capability broker: %w", err)
	}
	return nil
}

// applySwarmQuota makes the stored two-pool concurrency quota the one this boot
// enforces. The protocol defaults apply to a daemon that stored none, so a
// fresh data directory starts with the WorkBee pool wide open.
func (d *Daemon) applySwarmQuota() error {
	if d.dispatch == nil {
		return nil
	}
	if err := d.dispatch.swarm().setPolicy(d.settings.swarmQuota()); err != nil {
		return fmt.Errorf("honeycombd: apply the swarm concurrency quota: %w", err)
	}
	return nil
}

// dataDirMode keeps everybody but the owner out of the data directory.
const dataDirMode = 0o700

// The log file inside the data directory.
const (
	logsDirName = "logs"
	logFileName = "honeycombd.log"
)

// openLog opens the log file. A daemon without one still works, so a failure is
// only reported.
func openLog(cfg Config) (*slog.Logger, io.Closer) {
	logger, file, err := daemonlog.Open(filepath.Join(cfg.DataDir, logsDirName, logFileName), daemonlog.Options{})
	if err != nil {
		fmt.Fprintf(cfg.Log, "honeycombd: running without a log file: %v\n", err)
		return daemonlog.Discard(), io.NopCloser(nil)
	}
	return logger, file
}

// httpServer wraps one gateway handler. The gateway itself serves through
// http.Serve, which cannot shut down gracefully; owning the server keeps the
// shutdown of Close orderly.
func (d *Daemon) httpServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: requestHeaderTimeout,
	}
}

// serve runs one listener and reports an unexpected stop on Errors.
func (d *Daemon) serve(name string, srv *http.Server, ln net.Listener) {
	err := srv.Serve(ln)
	if err == nil || errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return
	}
	d.logger.Error("listener stopped", "listener", name, daemonlog.ErrorKey, err)
	select {
	case d.errs <- fmt.Errorf("honeycombd: %s gateway stopped: %w", name, err):
	default:
	}
}

// startEventBridge forwards the runtime event stream into the gateway event
// log, so a client subscribing with last_seq sees work, supervision and
// telemetry events as they happen.
func (d *Daemon) startEventBridge(rt *runtime.Runtime) error {
	source, cancelSource, err := rt.SubscribeEvents(d.cfg.EventBuffer)
	if err != nil {
		return fmt.Errorf("honeycombd: subscribe runtime events: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.bridgeCancel = func() {
		cancel()
		cancelSource()
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-source:
				if !ok {
					return
				}
				payload, err := json.Marshal(ev)
				if err != nil {
					continue
				}
				kind := strings.TrimSpace(ev.Kind)
				if kind == "" {
					kind = "runtime.event"
				}
				stamp := ev.CreatedAt
				if stamp.IsZero() {
					stamp = d.now().UTC()
				}
				d.events.Append(gateway.GatewayEvent{
					Type:      kind,
					Payload:   payload,
					Timestamp: stamp,
				})
			}
		}
	}()
	return nil
}

// Close stops the daemon in the order that keeps every in-flight run
// observable and every resource released: the supervision tree, the swarm
// broker, the bot gateway, the gateway listeners, the PTY sessions, the plugin
// host and finally the HiveWork store. It is idempotent.
func (d *Daemon) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	// The merge train stops before the listeners close, so no step of it lands a
	// pull request while the daemon gives up the repository.
	if d.mergeTrain != nil {
		d.mergeTrain.close()
	}
	// A switch of the remote listener that is on its way gives up here instead
	// of binding a listener this close would never stop.
	d.closing.Store(true)
	d.started = false
	lock := d.lock
	d.lock = nil
	rt, bots, bridgeCancel := d.rt, d.bots, d.bridgeCancel
	d.rt = nil
	d.startedAt = time.Time{}
	d.mu.Unlock()

	var firstErr error
	record := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	d.connectors.close()
	d.dispatch.close()
	// The profiling socket goes first: a profile of a half closed daemon is
	// not one anyone asked for, and the file it created has to be gone before
	// the data directory is given up.
	record(d.stopDebugProfile())
	// The governor walks over the agents and the capability pool, so it stops
	// before either of them goes away.
	if governor := d.governor; governor != nil {
		governor.stop()
	}
	// The rebuilds of the hex map read the agents and the work of the runtime,
	// so they stop before either of them goes away.
	d.hexMap.close()
	// The agents write into the transcript, so they stop before anything they
	// report to.
	if d.agents != nil {
		record(d.agents.Close(ctx))
	}
	// The WorkBee conversations that ran inside this process stop with the
	// agents that drove them, before the broker they share goes away.
	record(d.closeEmbeddedWorkBee(ctx))
	if rt != nil {
		if sup := rt.Supervisor(); sup != nil {
			record(sup.Close(ctx))
		}
		if broker := rt.Broker(); broker != nil {
			record(broker.Close(ctx))
		}
	}
	if bots != nil {
		record(bots.Stop(ctx))
	}
	if bridgeCancel != nil {
		bridgeCancel()
	}
	// The Intellect bridge writes into the same event log, so it stops before the
	// gateways that serve it go away.
	if d.intellect != nil {
		record(d.intellect.Close(ctx))
	}
	record(d.closeGateway(ctx))
	// The loopback HTTP virtual MCP is reachable by an agent of this machine, so
	// it stops before the broker it forwards to.
	record(d.stopVirtualMCPHTTP(ctx))
	d.pty.CloseAll()
	if d.plugins != nil {
		record(d.plugins.Close(ctx))
	}
	if rt != nil {
		record(rt.Close(ctx))
	}
	// The MCP servers of the unified store are children of this daemon, so they
	// stop after everything that could still call them.
	if d.firewall != nil {
		if pool := d.firewall.Pool(); pool != nil {
			record(pool.Close())
		}
	}
	// The session action router owns the goroutines of the bot mailboxes, so it
	// stops after the runtime its approvals are routed to.
	if d.genuiRouter != nil {
		record(d.genuiRouter.Close(ctx))
	}
	// The session store holds the one open handle of its index, so it is closed
	// once every writer (agents, gateways, routers) has stopped and before the
	// data directory is given up: a open index would keep the folder pinned on
	// Windows.
	if d.sessions != nil {
		record(d.sessions.Close())
	}
	if firstErr != nil {
		d.logger.Error("daemon stopped", daemonlog.ErrorKey, firstErr)
	} else {
		d.logger.Info("daemon stopped")
	}
	record(d.logFile.Close())
	// The data directory is the last thing the daemon gives up: everything that
	// could still write inside it has stopped by here.
	record(lock.release())
	return firstErr
}

// closeGateway shuts both HTTP servers down and closes their listeners.
func (d *Daemon) closeGateway(ctx context.Context) error {
	var firstErr error
	if err := shutdownServer(ctx, d.localHTTP, d.localLn); err != nil {
		firstErr = err
	}
	if err := d.stopRemoteListener(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// LocalHandler reports the HTTP handler of the trusted local control plane,
// which is what the unix socket serves.
func (d *Daemon) LocalHandler() http.Handler { return d.local.Handler() }

// RemoteHandler reports the HTTP handler of the authenticated listener, which
// only serves the read-only subset of methods.
func (d *Daemon) RemoteHandler() http.Handler { return d.remote.Handler() }

// ReadModels exposes the read model store of the daemon.
func (d *Daemon) ReadModels() *gateway.ReadModelStore { return d.readModels }

// Events exposes the gateway event log of the daemon.
func (d *Daemon) Events() *gateway.MemoryEventSource { return d.events }

// Pairing exposes the pairing manager of the daemon.
func (d *Daemon) Pairing() *gateway.PairingManager { return d.pairing }

// PluginHost exposes the plugin host of the daemon.
func (d *Daemon) PluginHost() *plugins.Host { return d.plugins }

// GenUI exposes the GenUI presentation runtime of the daemon.
func (d *Daemon) GenUI() *genui.Runtime { return d.genui }

// GenUIRouter exposes the session action router every GenUI action goes through.
func (d *Daemon) GenUIRouter() *orchestrator.SessionActionRouter { return d.genuiRouter }

// Firewall exposes the capability broker firewall of the daemon.
func (d *Daemon) Firewall() *capbroker.Firewall { return d.firewall }

// VirtualMCP exposes the virtual MCP server the runtime carries.
func (d *Daemon) VirtualMCP() *capbroker.VirtualMCP { return d.virtualMCP }

// Capabilities exposes the unified capability store of the daemon.
func (d *Daemon) Capabilities() *capabilitiesStore { return d.capabilities }

// Runtime reports the opened runtime, or nil before Start or after Close.
func (d *Daemon) Runtime() *runtime.Runtime {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rt
}

// StartedAt reports when the daemon started serving, or the zero time before
// Start and after Close.
func (d *Daemon) StartedAt() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.startedAt
}

// Uptime reports how long the daemon has been serving in seconds. A daemon that
// is not serving reports zero.
func (d *Daemon) Uptime() float64 {
	started := d.StartedAt()
	if started.IsZero() {
		return 0
	}
	uptime := d.now().Sub(started).Seconds()
	if uptime < 0 {
		return 0
	}
	return uptime
}

// workbeeProcessEnv injects the selected WorkBee provider settings into the
// WorkBee ACP process. Third-party providers never receive these variables, and
// a host value with the same name is removed from their environment.
func (d *Daemon) workbeeProcessEnv(profile acp.AgentProfile) acp.ProcessEnv {
	managed := []string{
		bee.WorkBeeModelEnv,
		bee.WorkBeeProviderEnv,
		bee.WorkBeeBaseURLEnv,
		bee.WorkBeeAPIKeyEnv,
		bee.WorkBeeExtraHeadersEnv,
	}
	if profile.ProviderID != "workbee" {
		return acp.ProcessEnv{Unset: managed}
	}
	plan, model, ok := d.settings.WorkBeeTarget()
	if !ok {
		return acp.ProcessEnv{}
	}
	headers := make(map[string]string, len(plan.ExtraHeaders))
	for name, value := range plan.ExtraHeaders {
		headers[name] = value
	}
	rawHeaders, err := json.Marshal(headers)
	if err != nil {
		rawHeaders = []byte("{}")
	}
	return acp.ProcessEnv{Set: map[string]string{
		bee.WorkBeeModelEnv:        model,
		bee.WorkBeeProviderEnv:     plan.wireProtocol(),
		bee.WorkBeeBaseURLEnv:      strings.TrimSpace(plan.BaseURL),
		bee.WorkBeeAPIKeyEnv:       plan.credential(),
		bee.WorkBeeExtraHeadersEnv: string(rawHeaders),
	}}
}

// workBeeModelBroker rewrites the model of every spawned bee to the WorkBee
// model selected in the settings before the run is queued.
type workBeeModelBroker struct {
	bee.Broker
	model func() (string, bool)
}

// Spawn applies the selected model and delegates the spawn to the inner broker.
func (b *workBeeModelBroker) Spawn(ctx context.Context, spec bee.RunSpec) (bee.RunHandle, error) {
	if b.model != nil {
		if model, ok := b.model(); ok && strings.TrimSpace(model) != "" {
			spec.Model = model
		}
	}
	return b.Broker.Spawn(ctx, spec)
}

// newWorkBeeBroker builds the WorkBee broker of the daemon and connects its
// model client to the selected subscription plan. Without a selection the
// broker keeps the existing environment driven WorkBee behaviour.
func (d *Daemon) newWorkBeeBroker(cfg bee.Config) (bee.Broker, error) {
	cfg.LLMFactory = bee.LLMFactoryFrom(func(bee.RunSpec) (bee.ProviderConfig, bool, error) {
		plan, _, ok := d.settings.WorkBeeTarget()
		if !ok {
			return bee.ProviderConfig{}, false, nil
		}
		headers := make(map[string]string, len(plan.ExtraHeaders))
		for name, value := range plan.ExtraHeaders {
			headers[name] = value
		}
		return bee.ProviderConfig{
			Provider:     plan.wireProtocol(),
			BaseURL:      strings.TrimSpace(plan.BaseURL),
			APIKey:       plan.credential(),
			ExtraHeaders: headers,
		}, true, nil
	})
	broker, err := bee.NewBroker(cfg)
	if err != nil {
		return nil, err
	}
	return &workBeeModelBroker{
		Broker: broker,
		model: func() (string, bool) {
			_, model, ok := d.settings.WorkBeeTarget()
			return model, ok
		},
	}, nil
}

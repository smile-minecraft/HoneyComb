package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/configstore"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/plugins"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// methodConfigGet is the read method of the unified config: the settings of this
// computer and the revision they carry. config.schema reports the schema and the
// revision, config.patch and config.rollback write one; config.get is the read a
// screen does before it patches.
const methodConfigGet = "config.get"

// configWire is the answer of config.get: the settings the config carries and
// the revision a patch has to name.
type configWire struct {
	// Revision is the config revision the settings were read at.
	Revision int64 `json:"revision"`
	// Config is the unified config of this computer.
	Config configstore.Settings `json:"config"`
	// CallerScope is the scope the daemon resolved for the connection that asked.
	CallerScope protocol.CallerScope `json:"callerScope"`
	// Writable reports whether the caller may patch the config at all, so a
	// screen knows whether to offer an edit control before it tries one.
	Writable bool `json:"writable"`
}

// configService is the daemon side of the unified config of this computer: the
// store, the watcher that folds a hand edited file in, the L2 confirmations the
// ade_* methods are guarded by and the guard rail of the RPC surface.
type configService struct {
	store     *configstore.Store
	approvals *gateway.ADEApprovals
	guards    *gateway.ADEGuardRail

	// publish hands one config.changed event to the connected clients.
	publish func(protocol.ConfigChangedEvent)
	// pluginHost reports the plugin host of the daemon. It is a function so the
	// config service never holds a host that a test replaces.
	pluginHost func() *plugins.Host

	mu        sync.Mutex
	watchStop context.CancelFunc
	watchDone chan struct{}
	closeOnce sync.Once
	// brokerTools records that the broker owned ade_* tools were installed on the
	// firewall, so they are installed once.
	brokerTools bool
	// hotStop and hotDone own the scan that reloads a plugin whose files changed
	// while it runs.
	hotStop context.CancelFunc
	hotDone chan struct{}
}

// configstoreDefaults reports the default settings the schema declares, which is
// what an appearance reset restores.
func configstoreDefaults() configstore.Settings { return configstore.DefaultSettings() }

// configService returns the unified config service of this data directory,
// opening it on first use. Every caller sees the same service and the same
// failure, so the daemon never opens a second store on one directory.
func (d *Daemon) configService() (*configService, error) {
	if d.settings == nil {
		return nil, errors.New("honeycombd: the config needs the settings store of this daemon")
	}
	d.settings.configOnce.Do(func() {
		d.settings.configSvc, d.settings.configErr = d.openConfigService()
	})
	return d.settings.configSvc, d.settings.configErr
}

// openConfigService opens the store of one data directory, folds a legacy
// studio.json in and starts the watcher that hot reloads a hand edited file.
func (d *Daemon) openConfigService() (*configService, error) {
	dir := strings.TrimSpace(d.cfg.DataDir)
	if dir == "" && d.settings != nil {
		dir = filepath.Dir(d.settings.path)
	}
	store, err := configstore.Open(dir)
	if err != nil {
		return nil, err
	}
	if _, err := configstore.MigrateStudioJSON(store, filepath.Join(dir, configstore.StudioConfigFileName)); err != nil {
		return nil, err
	}
	approvals := gateway.NewADEApprovals()
	service := &configService{
		store:      store,
		approvals:  approvals,
		guards:     gateway.NewADEGuardRail(approvals),
		pluginHost: func() *plugins.Host { return d.plugins },
	}
	service.publish = func(event protocol.ConfigChangedEvent) { d.publish(client.EventConfigChanged, event) }
	// Every change the store applies, whoever made it, is published once, so the
	// studio and the command line follow a change the lead agent made and the
	// other way round.
	store.Subscribe(service.publish)
	watcher, err := store.WatchConfig(configstore.WatchOptions{})
	if err != nil {
		return nil, err
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	service.watchStop = cancel
	service.watchDone = done
	go func() {
		defer close(done)
		if err := watcher.Run(watchCtx); err != nil && !errors.Is(err, context.Canceled) {
			d.logger.Warn("config watcher stopped", "error", err)
		}
	}()
	hotCtx, hotCancel := context.WithCancel(context.Background())
	hotDone := make(chan struct{})
	service.hotStop = hotCancel
	service.hotDone = hotDone
	go func() {
		defer close(hotDone)
		d.watchPluginChanges(hotCtx, pluginHotReloadInterval)
	}()
	return service, nil
}

// Close stops the config watcher of one daemon. It is called from the shutdown
// path so a stopped daemon leaves no watcher behind.
func (d *Daemon) closeConfigService() {
	if d.settings == nil {
		return
	}
	d.settings.configOnce.Do(func() {})
	service := d.settings.configSvc
	if service == nil {
		return
	}
	service.close()
}

// close stops the watcher of one config service. Closing twice is not an error.
func (s *configService) close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		stop := s.watchStop
		done := s.watchDone
		hotStop := s.hotStop
		hotDone := s.hotDone
		s.mu.Unlock()
		if stop != nil {
			stop()
		}
		if hotStop != nil {
			hotStop()
		}
		for _, finished := range []chan struct{}{done, hotDone} {
			if finished == nil {
				continue
			}
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
			}
		}
	})
}

// --- config.* RPC ----------------------------------------------------------

// handleConfigSchema answers config.schema: the reflected schema, the revision a
// patch has to name and the caller scope the answer was built for.
func (d *Daemon) handleConfigSchema(ctx context.Context, _ json.RawMessage) (any, error) {
	service, err := d.configService()
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	caller, _ := gateway.CallerFromContext(ctx)
	return client.ConfigSchemaView{
		Schema:      service.store.Schema(),
		Revision:    service.store.Revision(),
		CallerScope: caller.Scope(),
	}, nil
}

// handleConfigGet answers config.get: the settings of this computer, the
// revision they carry and whether the caller may patch them.
func (d *Daemon) handleConfigGet(ctx context.Context, _ json.RawMessage) (any, error) {
	service, err := d.configService()
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	caller, _ := gateway.CallerFromContext(ctx)
	return configWire{
		Revision:    service.store.Revision(),
		Config:      service.store.Settings(),
		CallerScope: caller.Scope(),
		Writable:    caller.CanWriteConfig(protocol.ConfigField{WriteScopes: []protocol.CallerScope{protocol.CallerScopeLocalStudio, protocol.CallerScopeLocalCLI, protocol.CallerScopeLocalLeadAgent}}),
	}, nil
}

// handleConfigPatch answers config.patch: it applies one patch built against a
// known revision. The origin of the change is the caller the gateway resolved,
// never what the request says, and a field the caller may not write is refused
// before the schema looks at it.
func (d *Daemon) handleConfigPatch(ctx context.Context, params json.RawMessage) (any, error) {
	service, err := d.configService()
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	var patch protocol.ConfigPatch
	if err := decodeParams(params, &patch); err != nil {
		return nil, err
	}
	caller, ok := gateway.CallerFromContext(ctx)
	if !ok || !caller.Trusted() {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: "a config patch needs an authenticated caller"}
	}
	if err := service.authorizeMutations(caller, patch.Mutations); err != nil {
		return nil, &gateway.RPCError{Code: gateway.CodeADEPolicyDenied, Message: err.Error()}
	}
	// The origin is the caller, so config.changed names the surface that made
	// the change and no client can claim to be another one.
	patch.Origin = caller.ConfigOrigin()
	result, err := service.store.Patch(patch)
	if err != nil {
		return nil, configRPCError(err)
	}
	return result, nil
}

// handleConfigRollback answers config.rollback: it restores the values of an
// earlier revision as a new revision of its own.
func (d *Daemon) handleConfigRollback(ctx context.Context, params json.RawMessage) (any, error) {
	service, err := d.configService()
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	var rollback protocol.ConfigRollback
	if err := decodeParams(params, &rollback); err != nil {
		return nil, err
	}
	caller, ok := gateway.CallerFromContext(ctx)
	if !ok || !caller.Trusted() {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: "a config rollback needs an authenticated caller"}
	}
	rollback.Origin = caller.ConfigOrigin()
	result, err := service.store.Rollback(rollback)
	if err != nil {
		return nil, configRPCError(err)
	}
	return result, nil
}

// authorizeMutations refuses every mutation the caller may not write: a field
// the schema marks read only and a field whose write scopes exclude the caller
// are both refused, so the trust boundary of the workspace stays shut for every
// scope including a local one.
func (s *configService) authorizeMutations(caller gateway.Caller, mutations []protocol.ConfigMutation) error {
	schema := s.store.Schema()
	for _, mutation := range mutations {
		field, ok := schema.Field(mutation.Path)
		if !ok {
			return fmt.Errorf("%q is not a field of the config", mutation.Path)
		}
		if field.ReadOnly {
			return fmt.Errorf("%s is read only: it is a trust boundary and never patched", mutation.Path)
		}
		if !caller.CanWriteConfig(field) {
			return fmt.Errorf("caller scope %q may not write %s", caller.Scope(), mutation.Path)
		}
	}
	return nil
}

// configRPCError turns one config store failure into the RPC error a client
// understands: a stale revision is a conflict that carries the current one, an
// invalid value is an invalid-params answer, everything else is internal.
func configRPCError(err error) error {
	var conflict *configstore.RevisionConflictError
	if errors.As(err, &conflict) {
		return &gateway.RPCError{
			Code:    gateway.CodeADEPolicyDenied,
			Message: fmt.Sprintf("%s (expectedRevision %d, currentRevision %d)", conflict.Error(), conflict.Expected, conflict.Current),
		}
	}
	switch {
	case errors.Is(err, configstore.ErrInvalidConfig), errors.Is(err, configstore.ErrUnknownRevision):
		return &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	var validation *protocol.ValidationError
	if errors.As(err, &validation) {
		return &gateway.RPCError{Code: codeInvalidParams, Message: err.Error()}
	}
	return &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
}

// registerConfigMethods installs the config.* methods and the ade_* surface of
// this computer on both listeners: the local socket serves every local scope and
// a paired device reads the config without writing it.
func (d *Daemon) registerConfigMethods() error {
	local := map[string]gateway.RPCHandlerFunc{
		client.MethodConfigSchema:   d.handleConfigSchema,
		methodConfigGet:             d.handleConfigGet,
		client.MethodConfigPatch:    d.handleConfigPatch,
		client.MethodConfigRollback: d.handleConfigRollback,
	}
	for name, handler := range local {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	// The config methods a paired device may call are read only: writing the
	// config of this computer stays on the trusted local transport.
	for _, name := range client.ConfigReadOnlyMethods() {
		handler, ok := local[name]
		if !ok {
			continue
		}
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	if err := d.registerADEMethods(); err != nil {
		return err
	}
	return nil
}

// registerADEMethods installs the ade_* surface on the trusted local socket
// only, wrapped in the guard rail that resolves the caller scope of each call.
// The tools the lead agent of a project uses and these methods are the same
// surface, so a call made through one of them is held to the same rails as a
// call made through the other.
func (d *Daemon) registerADEMethods() error {
	service, err := d.configService()
	if err != nil {
		return err
	}
	handlers := map[string]gateway.RPCHandlerFunc{
		gateway.MethodADEConfigGet:       d.handleADEConfigGet,
		gateway.MethodADEConfigPatch:     d.handleADEConfigPatch,
		gateway.MethodADEAppearanceReset: d.handleADEAppearanceReset,
		gateway.MethodADEPluginReload:    d.handleADEPluginReload,
		gateway.MethodADEPluginEnable:    d.handleADEPluginEnable,
		gateway.MethodADEConfirm:         d.handleADEConfirm,
		gateway.MethodADECredentialRead:  d.handleADECredentialRead,
		gateway.MethodADEWorkspaceTrust:  d.handleADEWorkspaceTrust,
		gateway.MethodADELoopbackSet:     d.handleADELoopbackSet,
	}
	for name, handler := range handlers {
		if err := d.local.RegisterMethod(name, service.guards.Wrap(name, handler)); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	// The ade_* tools of the capability broker are installed here, once, so the
	// agent surface and the RPC surface share one backend and one confirmation
	// book.
	if d.firewall != nil {
		if err := service.registerBrokerTools(d.firewall); err != nil {
			return err
		}
	}
	return nil
}

// --- ade_* RPC -------------------------------------------------------------

// handleADEConfirm answers ade.confirm: it records that the person at this
// computer confirmed one L2 action for one subject. Only a local surface passes
// the guard rail of this method, so an agent can never confirm its own action.
func (d *Daemon) handleADEConfirm(ctx context.Context, params json.RawMessage) (any, error) {
	service, err := d.configService()
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	var request struct {
		Method    string `json:"method"`
		Subject   string `json:"subject"`
		SessionID string `json:"sessionId"`
		TTLSecond int    `json:"ttlSeconds"`
	}
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	caller, _ := gateway.CallerFromContext(ctx)
	guard, known := gateway.ADEGuardFor(request.Method)
	if !known {
		return nil, &gateway.RPCError{Code: codeInvalidParams, Message: "unknown ade method " + request.Method}
	}
	if guard.Tier != gateway.ADETierLocalConfirm {
		return nil, &gateway.RPCError{
			Code:    codeInvalidParams,
			Message: request.Method + " is not an L2 method, so it needs no confirmation",
		}
	}
	approval := gateway.ADEApproval{
		Method:     request.Method,
		SessionID:  strings.TrimSpace(request.SessionID),
		Subject:    strings.TrimSpace(request.Subject),
		ApprovedBy: caller.Scope(),
	}
	if request.TTLSecond > 0 {
		approval.ExpiresAt = d.now().Add(time.Duration(request.TTLSecond) * time.Second)
	}
	if err := service.approvals.Grant(approval); err != nil {
		return nil, &gateway.RPCError{Code: gateway.CodeADEPolicyDenied, Message: err.Error()}
	}
	return map[string]any{"confirmed": true, "method": approval.Method, "subject": approval.Subject}, nil
}

// handleADEConfigGet answers ade.config.get: the appearance settings of this
// computer and the revision a change has to name. The guard rail has already
// checked that the caller is the lead agent of a project.
func (d *Daemon) handleADEConfigGet(_ context.Context, _ json.RawMessage) (any, error) {
	service, err := d.configService()
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	appearance, revision, err := service.ADEAppearance()
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	return map[string]any{
		"revision":   revision,
		"appearance": appearance,
		"bounds": map[string]any{
			"uiScaleMin":  configstore.MinUIScale,
			"uiScaleMax":  configstore.MaxUIScale,
			"fontSizeMin": configstore.MinFontSize,
			"fontSizeMax": configstore.MaxFontSize,
			"contrastMin": configstore.MinContrastRatio,
		},
	}, nil
}

// adeL1Paths are the config paths the ade_* RPC surface may patch: the same
// appearance settings the broker tool surface may change, so one surface can
// never reach around the other.
var adeL1Paths = []string{
	"appearance.theme",
	"appearance.uiScale",
	"appearance.fontSize",
	"appearance.colors",
}

// handleADEConfigPatch answers ade.config.patch: one L1 appearance change built
// against a known revision. A path outside the appearance settings is refused
// here as well as in the broker, so the trust boundary of the workspace is not
// reachable through this method either.
func (d *Daemon) handleADEConfigPatch(ctx context.Context, params json.RawMessage) (any, error) {
	service, err := d.configService()
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	var request struct {
		Path             string          `json:"path"`
		Key              string          `json:"key"`
		Value            json.RawMessage `json:"value"`
		ExpectedRevision int64           `json:"expectedRevision"`
		Reason           string          `json:"reason"`
	}
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	path := strings.TrimSpace(request.Path)
	if path == "" || !isADEL1Path(path) {
		return nil, &gateway.RPCError{
			Code:    gateway.CodeADEPolicyDenied,
			Message: fmt.Sprintf("%q is not an appearance setting the ade guard rail allows", request.Path),
		}
	}
	caller, _ := gateway.CallerFromContext(ctx)
	result, err := service.ADEPatch(capbroker.ADEPatchRequest{
		Path:             path,
		Key:              strings.TrimSpace(request.Key),
		Value:            request.Value,
		ExpectedRevision: request.ExpectedRevision,
		Origin:           caller.ConfigOrigin(),
		Reason:           strings.TrimSpace(request.Reason),
	})
	if err != nil {
		return nil, configRPCError(err)
	}
	return result, nil
}

// handleADEAppearanceReset answers ade.appearance.reset: it restores the
// appearance defaults, which is the one click undo that keeps a bad L1 value
// from locking the interface.
func (d *Daemon) handleADEAppearanceReset(ctx context.Context, params json.RawMessage) (any, error) {
	service, err := d.configService()
	if err != nil {
		return nil, &gateway.RPCError{Code: codeInternalError, Message: err.Error()}
	}
	var request struct {
		ExpectedRevision int64 `json:"expectedRevision"`
	}
	if err := decodeParams(params, &request); err != nil {
		return nil, err
	}
	caller, _ := gateway.CallerFromContext(ctx)
	result, err := service.ADEResetAppearance(caller.ConfigOrigin(), request.ExpectedRevision)
	if err != nil {
		return nil, configRPCError(err)
	}
	return result, nil
}

// isADEL1Path reports whether one path is an appearance setting the ade_*
// surface may patch.
func isADEL1Path(path string) bool {
	for _, allowed := range adeL1Paths {
		if path == allowed {
			return true
		}
	}
	return false
}

// handleADECredentialRead is the credential read of the ade_* surface. The guard
// rail refuses it before this handler runs; it answers a refusal too, so a
// caller that reached it some other way still gets no credential.
func (d *Daemon) handleADECredentialRead(_ context.Context, _ json.RawMessage) (any, error) {
	return nil, &gateway.RPCError{
		Code:    gateway.CodeADEPolicyDenied,
		Message: gateway.MethodADECredentialRead + " is never allowed: a credential never leaves the secret store in plaintext",
	}
}

// handleADEWorkspaceTrust is the workspace trust switch of the ade_* surface. It
// is never allowed: approving a workspace is a decision of the person at this
// computer.
func (d *Daemon) handleADEWorkspaceTrust(_ context.Context, _ json.RawMessage) (any, error) {
	return nil, &gateway.RPCError{
		Code:    gateway.CodeADEPolicyDenied,
		Message: gateway.MethodADEWorkspaceTrust + " is never allowed: a workspace is approved by the person at this computer",
	}
}

// handleADELoopbackSet is the loopback listener switch of the ade_* surface. It
// is never allowed: no tool opens the daemon to a network.
func (d *Daemon) handleADELoopbackSet(_ context.Context, _ json.RawMessage) (any, error) {
	return nil, &gateway.RPCError{
		Code:    gateway.CodeADEPolicyDenied,
		Message: gateway.MethodADELoopbackSet + " is never allowed: the loopback restriction is never switched off by a tool",
	}
}

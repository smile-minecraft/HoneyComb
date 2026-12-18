package plugins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Audit event kinds the plugin host publishes on the protocol event stream.
const (
	// EventPluginDiscovered reports a plugin directory that parsed cleanly.
	EventPluginDiscovered = "plugin.discovered"
	// EventPluginRejected reports a plugin directory the host refused.
	EventPluginRejected = "plugin.rejected"
	// EventPluginTrustDenied reports a project plugin blocked by workspace trust.
	EventPluginTrustDenied = "plugin.trust.denied"
	// EventPluginTrustApproved reports a workspace the user trusted explicitly.
	EventPluginTrustApproved = "plugin.trust.approved"
	// EventPluginEnabled reports a plugin that became active.
	EventPluginEnabled = "plugin.enabled"
	// EventPluginDisabled reports a plugin that stopped serving requests.
	EventPluginDisabled = "plugin.disabled"
	// EventPluginUnloaded reports a plugin removed from the host.
	EventPluginUnloaded = "plugin.unloaded"
	// EventPluginPermissionDenied reports a capability the firewall refused.
	EventPluginPermissionDenied = "plugin.permission.denied"
	// EventPluginRuntimeTimeout reports an invocation cut short by its deadline.
	EventPluginRuntimeTimeout = "plugin.runtime.timeout"
	// EventPluginRuntimeCrash reports a plugin process that died unexpectedly.
	EventPluginRuntimeCrash = "plugin.runtime.crash"
	// EventPluginRuntimeRestart reports a supervised restart after a crash.
	EventPluginRuntimeRestart = "plugin.runtime.restart"
	// EventPluginUIPatched reports declarative UI patches for one surface.
	EventPluginUIPatched = "plugin.ui.patched"
)

// Auditor publishes plugin audit events on a protocol.EventSink. A nil sink
// turns audit reporting into a counter so that a host without an event stream
// stays usable; every other failure is surfaced to the caller.
type Auditor struct {
	sink   protocol.EventSink
	now    func() time.Time
	prefix string
	seq    atomic.Int64
	drops  atomic.Int64
}

// NewAuditor returns an auditor that publishes on sink. The event id prefix is
// randomised so that events from two hosts never collide.
func NewAuditor(sink protocol.EventSink) *Auditor {
	return &Auditor{
		sink:   sink,
		now:    time.Now,
		prefix: randomEventPrefix(),
	}
}

// randomEventPrefix returns eight random hex characters, falling back to a
// constant when the entropy source is unavailable.
func randomEventPrefix() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "host"
	}
	return hex.EncodeToString(buf[:])
}

// Sink reports the event sink the auditor was built with.
func (a *Auditor) Sink() protocol.EventSink { return a.sink }

// Dropped reports how many audit events could not be delivered.
func (a *Auditor) Dropped() int64 { return a.drops.Load() }

// Emit publishes one audit event. Payload is marshalled to JSON; pass a
// json.RawMessage to publish it unchanged.
func (a *Auditor) Emit(ctx context.Context, kind string, payload any) error {
	var body json.RawMessage
	switch typed := payload.(type) {
	case nil:
		body = nil
	case json.RawMessage:
		body = typed
	default:
		encoded, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("plugins: encoding %s payload: %w", kind, err)
		}
		body = encoded
	}
	sink := a.sink
	if sink == nil {
		a.drops.Add(1)
		return nil
	}
	seq := a.seq.Add(1)
	event := protocol.Event{
		Seq:       seq,
		EventID:   fmt.Sprintf("plugin_%s_%d", a.prefix, seq),
		Kind:      kind,
		Actor:     "honeycomb.plugins",
		Payload:   body,
		CreatedAt: a.now().UTC(),
	}
	if err := sink.EmitEvent(ctx, event); err != nil {
		a.drops.Add(1)
		return fmt.Errorf("plugins: emitting %s: %w", kind, err)
	}
	return nil
}

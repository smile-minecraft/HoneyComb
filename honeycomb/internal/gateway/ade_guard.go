package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// CodeADEPolicyDenied is the JSON-RPC error code of a call the ade_* guard
// rails refused. It is its own code so a client can tell a refusal by policy
// from a malformed request or a failure.
const CodeADEPolicyDenied = -32010

// ADETier is the guard rail of one ade_* method: what an agent may do to the
// settings of the computer it runs on, and what it may never do.
type ADETier string

const (
	// ADETierRealtime is L1: the change takes effect at once and one emergency
	// reset undoes it, so a bad value can never lock the interface.
	ADETierRealtime ADETier = "L1"
	// ADETierLocalConfirm is L2: the change is a decision of the person at this
	// computer and needs a confirmation only a local surface can give.
	ADETierLocalConfirm ADETier = "L2"
	// ADETierForbidden is L3: no caller, no scope and no confirmation makes it
	// allowed. The method exists so the refusal is explicit instead of an
	// accident of a missing registration.
	ADETierForbidden ADETier = "L3"
)

// ADE RPC method names. They are the RPC half of the broker owned ade_* tools:
// the tool surface a lead agent sees and the daemon methods a client calls
// enforce the same rails, so neither path can be used to reach around the
// other.
const (
	// MethodADEConfigGet reads the unified config of this computer.
	MethodADEConfigGet = "ade.config.get"
	// MethodADEConfigPatch patches the unified config of this computer.
	MethodADEConfigPatch = "ade.config.patch"
	// MethodADEAppearanceReset restores the appearance defaults: the one click
	// undo that keeps a bad L1 value from locking the interface.
	MethodADEAppearanceReset = "ade.appearance.reset"
	// MethodADEPluginReload reloads one plugin of this computer.
	MethodADEPluginReload = "ade.plugin.reload"
	// MethodADEPluginEnable switches one plugin of this computer on.
	MethodADEPluginEnable = "ade.plugin.enable"
	// MethodADEConfirm records that the person at this computer confirmed one
	// L2 action. Only a local surface may call it.
	MethodADEConfirm = "ade.confirm"
	// MethodADECredentialRead is the credential read of the tool surface. It is
	// L3: a credential never leaves the secret store in plaintext.
	MethodADECredentialRead = "ade.credential.read"
	// MethodADEWorkspaceTrust is the workspace trust switch. It is L3: no tool
	// may approve a workspace on behalf of the person at this computer.
	MethodADEWorkspaceTrust = "ade.workspace.trust"
	// MethodADELoopbackSet is the loopback listener switch. It is L3: no tool
	// may open the daemon to a network or switch its loopback restriction off.
	MethodADELoopbackSet = "ade.loopback.set"
)

// ADEGuard is the rail of one ade_* method: the tier it belongs to, the caller
// scopes that may reach it, and the parameter that names the thing an L2
// confirmation is about.
type ADEGuard struct {
	// Method is the RPC method name.
	Method string
	// Tier is the guard rail of the method.
	Tier ADETier
	// Scopes lists the caller scopes that may call the method. An empty list
	// means no scope may.
	Scopes []protocol.CallerScope
	// SubjectParam names the parameter that identifies what an L2 confirmation
	// is about, for example the plugin id of a reload. It is empty when the
	// method is not L2.
	SubjectParam string
	// Description is the one line a client shows about the rail.
	Description string
}

// Allows reports whether one caller scope may call the method at all. An L3
// method allows no scope, whatever the table says.
func (g ADEGuard) Allows(scope protocol.CallerScope) bool {
	if g.Tier == ADETierForbidden {
		return false
	}
	for _, allowed := range g.Scopes {
		if allowed == scope {
			return true
		}
	}
	return false
}

// adeGuards is the table of every ade_* method and its rail. It is a var so a
// test may check the whole table rather than one entry at a time.
var adeGuards = []ADEGuard{
	{
		Method:      MethodADEConfigGet,
		Tier:        ADETierRealtime,
		Scopes:      []protocol.CallerScope{protocol.CallerScopeLocalLeadAgent},
		Description: "read the unified config of this computer",
	},
	{
		Method:      MethodADEConfigPatch,
		Tier:        ADETierRealtime,
		Scopes:      []protocol.CallerScope{protocol.CallerScopeLocalLeadAgent},
		Description: "patch an appearance setting that takes effect at once",
	},
	{
		Method:      MethodADEAppearanceReset,
		Tier:        ADETierRealtime,
		Scopes:      []protocol.CallerScope{protocol.CallerScopeLocalLeadAgent, protocol.CallerScopeLocalStudio},
		Description: "restore the appearance defaults",
	},
	{
		Method:       MethodADEPluginReload,
		Tier:         ADETierLocalConfirm,
		Scopes:       []protocol.CallerScope{protocol.CallerScopeLocalLeadAgent},
		SubjectParam: "pluginId",
		Description:  "reload one plugin of this computer",
	},
	{
		Method:       MethodADEPluginEnable,
		Tier:         ADETierLocalConfirm,
		Scopes:       []protocol.CallerScope{protocol.CallerScopeLocalLeadAgent},
		SubjectParam: "pluginId",
		Description:  "switch one plugin of this computer on",
	},
	{
		Method:      MethodADEConfirm,
		Tier:        ADETierRealtime,
		Scopes:      []protocol.CallerScope{protocol.CallerScopeLocalStudio, protocol.CallerScopeLocalCLI},
		Description: "record the confirmation of the person at this computer",
	},
	{
		Method:      MethodADECredentialRead,
		Tier:        ADETierForbidden,
		Description: "a credential never leaves the secret store in plaintext",
	},
	{
		Method:      MethodADEWorkspaceTrust,
		Tier:        ADETierForbidden,
		Description: "a tool may never approve a workspace on behalf of the person at this computer",
	},
	{
		Method:      MethodADELoopbackSet,
		Tier:        ADETierForbidden,
		Description: "a tool may never switch the loopback restriction of the daemon off",
	},
}

// ADEGuards returns a copy of the guard table of every ade_* method.
func ADEGuards() []ADEGuard { return append([]ADEGuard(nil), adeGuards...) }

// ADEGuardFor reports the rail of one ade_* method.
func ADEGuardFor(method string) (ADEGuard, bool) {
	for _, guard := range adeGuards {
		if guard.Method == method {
			return guard, true
		}
	}
	return ADEGuard{}, false
}

// IsADEMethod reports whether a method name belongs to the agent driven
// settings surface. A method that does is always guarded, so a new ade_* method
// registered without a rail is refused instead of being served unguarded.
func IsADEMethod(method string) bool { return strings.HasPrefix(method, "ade.") }

// --- L2 confirmations ------------------------------------------------------

// ADEApproval is one L2 confirmation: the person at this computer approved one
// action of one agent session for one subject.
type ADEApproval struct {
	// Method is the guarded method the confirmation is about.
	Method string
	// SessionID is the agent session the confirmation was given to, so a
	// confirmation given to one session never authorises another.
	SessionID string
	// Subject names what was approved, for example the plugin id together with
	// the hash of its permissions and files, so an approval of one version of a
	// plugin never carries over to another.
	Subject string
	// ApprovedBy is the scenario scope of the person who approved it.
	ApprovedBy protocol.CallerScope
	// ExpiresAt is when the confirmation stops being usable.
	ExpiresAt time.Time
}

// approvalKey is the key one confirmation is stored under.
func (a ADEApproval) key() string {
	return a.Method + "\x00" + a.SessionID + "\x00" + a.Subject
}

// ADEApprovals is the store of L2 confirmations. Only a surface on this
// computer may grant one: a paired phone and an agent may not approve their own
// action, which is what makes an L2 rail a confirmation by a person.
type ADEApprovals struct {
	mu      sync.Mutex
	entries map[string]ADEApproval
	clock   func() time.Time
}

// NewADEApprovals returns an empty confirmation store.
func NewADEApprovals() *ADEApprovals {
	return &ADEApprovals{
		entries: make(map[string]ADEApproval),
		clock:   func() time.Time { return time.Now().UTC() },
	}
}

// WithClock replaces the clock the store reads, so an expiry can be tested
// without waiting for one.
func (b *ADEApprovals) WithClock(clock func() time.Time) *ADEApprovals {
	if clock != nil {
		b.clock = clock
	}
	return b
}

// Grant records one confirmation. Only a local surface may grant one, and the
// confirmation always expires. A confirmation given on the RPC surface names the
// session that may spend it; one given for the broker tool surface names only
// the subject, because the subject already is the exact permission set and file
// hash of the one plugin version that was approved.
func (b *ADEApprovals) Grant(approval ADEApproval) error {
	if approval.Method == "" || approval.Subject == "" {
		return fmt.Errorf("gateway: a confirmation needs a method and a subject")
	}
	if approval.ApprovedBy != protocol.CallerScopeLocalStudio && approval.ApprovedBy != protocol.CallerScopeLocalCLI {
		return fmt.Errorf("gateway: caller scope %q may not confirm an action; only a local surface may",
			approval.ApprovedBy)
	}
	now := b.clock()
	if !approval.ExpiresAt.After(now) {
		approval.ExpiresAt = now.Add(DefaultADEApprovalTTL)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	b.entries[approval.key()] = approval
	return nil
}

// DefaultADEApprovalTTL is how long one L2 confirmation stays usable.
const DefaultADEApprovalTTL = 5 * time.Minute

// Approved reports whether one confirmation is on record and still valid. A
// confirmation is single use: checking it consumes it, so approving one plugin
// reload never approves the next one.
func (b *ADEApprovals) Approved(method, sessionID, subject string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock()
	b.pruneLocked(now)
	key := ADEApproval{Method: method, SessionID: sessionID, Subject: subject}.key()
	approval, ok := b.entries[key]
	if !ok {
		return false
	}
	delete(b.entries, key)
	return approval.ExpiresAt.After(now)
}

// ApprovedSubject reports whether a confirmation is on record for one method
// and one subject, consuming it. It is the check the broker tool surface uses:
// there the confirmation is bound to the subject - the permission set and the
// file hash of one plugin - which is the binding that makes the approval mean
// exactly one version of one thing. The RPC surface additionally binds the
// confirmation to the session that spends it.
func (b *ADEApprovals) ApprovedSubject(method, subject string) bool {
	if method == "" || subject == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock()
	b.pruneLocked(now)
	for key, approval := range b.entries {
		if approval.Method != method || approval.Subject != subject {
			continue
		}
		delete(b.entries, key)
		return approval.ExpiresAt.After(now)
	}
	return false
}

// pruneLocked drops every expired confirmation. Callers must hold b.mu.
func (b *ADEApprovals) pruneLocked(now time.Time) {
	for key, approval := range b.entries {
		if !approval.ExpiresAt.After(now) {
			delete(b.entries, key)
		}
	}
}

// --- RPC middleware --------------------------------------------------------

// ADEGuardRail wraps the handlers of the ade_* methods with the rails resolved
// from the caller the gateway put in the context. It is the second half of the
// rule the broker enforces on the tool surface: the same scope decides both, so
// a method can never be reachable from one of them and refused by the other by
// accident.
type ADEGuardRail struct {
	approvals *ADEApprovals
}

// NewADEGuardRail returns a guard rail backed by the given confirmation store.
// A nil store means the rail issues its own, so an L2 method is never served
// unguarded.
func NewADEGuardRail(approvals *ADEApprovals) *ADEGuardRail {
	if approvals == nil {
		approvals = NewADEApprovals()
	}
	return &ADEGuardRail{approvals: approvals}
}

// Approvals exposes the confirmation store of the rail, so the local surfaces
// that confirm an L2 action record it in the same place the guard reads.
func (r *ADEGuardRail) Approvals() *ADEApprovals { return r.approvals }

// Wrap guards one RPC method with its rail. A method that is not in the table
// is refused, so a new ade_* method cannot be served before its rail is
// declared.
func (r *ADEGuardRail) Wrap(method string, handler RPCHandlerFunc) RPCHandlerFunc {
	guard, known := ADEGuardFor(method)
	return func(ctx context.Context, params json.RawMessage) (any, error) {
		if !known {
			return nil, &RPCError{
				Code:    CodeADEPolicyDenied,
				Message: fmt.Sprintf("%s has no ade guard rail and is refused", method),
			}
		}
		caller, ok := CallerFromContext(ctx)
		if !ok {
			return nil, &RPCError{
				Code:    codeUnauthorized,
				Message: fmt.Sprintf("%s requires an authenticated caller", method),
			}
		}
		if guard.Tier == ADETierForbidden {
			return nil, &RPCError{
				Code:    CodeADEPolicyDenied,
				Message: fmt.Sprintf("%s is never allowed: %s", method, guard.Description),
			}
		}
		if !guard.Allows(caller.Scope()) {
			return nil, &RPCError{
				Code:    CodeADEPolicyDenied,
				Message: fmt.Sprintf("caller scope %q may not call %s", caller.Scope(), method),
			}
		}
		if guard.Tier == ADETierLocalConfirm {
			subject := adeSubject(params, guard.SubjectParam)
			if subject == "" {
				return nil, &RPCError{
					Code:    codeInvalidParams,
					Message: fmt.Sprintf("%s needs %s to name what is being confirmed", method, guard.SubjectParam),
				}
			}
			if !r.approvals.Approved(method, caller.SessionID(), subject) {
				return nil, &RPCError{
					Code:    CodeADEPolicyDenied,
					Message: fmt.Sprintf("%s needs a confirmation from this computer for %q", method, subject),
				}
			}
		}
		return handler(ctx, params)
	}
}

// adeSubject reads the named string parameter of one ade_* call. A parameter a
// client sent in any other shape names no subject, so an L2 call is refused
// rather than confirmed by accident.
func adeSubject(params json.RawMessage, name string) string {
	if name == "" || len(strings.TrimSpace(string(params))) == 0 {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal(params, &fields); err != nil {
		return ""
	}
	value, ok := fields[name]
	if !ok {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

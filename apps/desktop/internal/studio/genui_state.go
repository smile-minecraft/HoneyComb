package studio

import (
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// GenUIStateStore is the central component-state container of the native GenUI
// renderer. Every artifact owns one entry, keyed by artifact id, that holds the
// signals a re-render must not recreate: the text and checkbox signals of form
// fields, the active index of each tabs node, the optimistic in-flight locks of
// submitted actions and the approval decisions already taken.
//
// A stream re-render or an applied patch rebuilds the element tree from the
// artifact's declarative nodes, but it never resets these signals, so a user who
// is typing into a form keeps their draft while the artifact around them is
// replaced.
type GenUIStateStore struct {
	mu        sync.Mutex
	artifacts map[string]*genuiArtifactState
}

// NewGenUIStateStore makes an empty component-state container.
func NewGenUIStateStore() *GenUIStateStore {
	return &GenUIStateStore{artifacts: map[string]*genuiArtifactState{}}
}

// Artifact returns the state of one artifact, creating it on first use.
func (s *GenUIStateStore) Artifact(artifactID string) *genuiArtifactState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.artifacts == nil {
		s.artifacts = map[string]*genuiArtifactState{}
	}
	state, ok := s.artifacts[artifactID]
	if !ok {
		state = newGenUIArtifactState()
		s.artifacts[artifactID] = state
	}
	return state
}

// Forget drops the state of one artifact, for example after the surface that
// rendered it closed.
func (s *GenUIStateStore) Forget(artifactID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.artifacts, artifactID)
}

// Prune forgets the component state of every node a new revision of the
// artifact no longer contains, so a patch that replaces a node with a new id
// does not leave the old draft, tab selection or approval decision behind.
// liveNodeIDs holds every node id of the new tree plus the approval id of every
// approval node in it, which is what genuiTreeIDs collects.
//
// State of a node that is still live is untouched, which is what lets a form
// keep what the user typed across a patch.
func (s *GenUIStateStore) Prune(artifactID string, liveNodeIDs map[string]bool) {
	s.mu.Lock()
	state, ok := s.artifacts[artifactID]
	s.mu.Unlock()
	if !ok {
		return
	}
	state.prune(liveNodeIDs)
}

// genuiTreeIDs collects the ids a rendered tree still owns: every node id and
// the approval id of every approval node. Prune keeps state keyed by those ids
// and drops the rest.
func genuiTreeIDs(root *pluginui.Node) map[string]bool {
	ids := map[string]bool{}
	var walk func(node *pluginui.Node)
	walk = func(node *pluginui.Node) {
		if node == nil {
			return
		}
		if id := strings.TrimSpace(node.ID); id != "" {
			ids[id] = true
		}
		if node.Type == protocol.UINodeApproval {
			if approvalID := strings.TrimSpace(node.Props.ApprovalID); approvalID != "" {
				ids[approvalID] = true
			}
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	walk(root)
	return ids
}

// Len reports how many artifacts currently hold component state.
func (s *GenUIStateStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.artifacts)
}

// genuiArtifactState holds the component state of one artifact. Every map is
// keyed by the node id the declarative tree addresses it by, which is what
// keeps state attached to a component across patches.
type genuiArtifactState struct {
	mu        sync.Mutex
	forms     map[string]*genuiFormState
	tabs      map[string]*ui.Signal[int]
	pending   map[string]struct{}
	decisions map[string]protocol.ApprovalStatus
}

func newGenUIArtifactState() *genuiArtifactState {
	return &genuiArtifactState{
		forms:     map[string]*genuiFormState{},
		tabs:      map[string]*ui.Signal[int]{},
		pending:   map[string]struct{}{},
		decisions: map[string]protocol.ApprovalStatus{},
	}
}

// genuiFormState holds the input signals of one form node: one text signal per
// field that accepts text and one boolean signal per checkbox.
//
// The field maps are read by the render pass and written by the first pass that
// seeds a field, so they carry their own lock, held for the map access only: a
// signal is safe to use once it has been handed out.
type genuiFormState struct {
	mu           sync.Mutex
	text         map[string]*ui.Signal[string]
	check        map[string]*ui.Signal[bool]
	textDefault  map[string]string
	checkDefault map[string]bool
}

// Form returns the form state of node, creating it on first use. Calling it
// again for the same node id returns the same signals with their current
// values, which is what survives a patch.
func (st *genuiArtifactState) Form(node *pluginui.Node) *genuiFormState {
	st.mu.Lock()
	defer st.mu.Unlock()
	form, ok := st.forms[node.ID]
	if !ok {
		form = &genuiFormState{
			text:         map[string]*ui.Signal[string]{},
			check:        map[string]*ui.Signal[bool]{},
			textDefault:  map[string]string{},
			checkDefault: map[string]bool{},
		}
		st.forms[node.ID] = form
	}
	return form
}

// Text returns the signal of one text field, seeded with fallback on first use.
func (f *genuiFormState) Text(name, fallback string) *ui.Signal[string] {
	f.mu.Lock()
	defer f.mu.Unlock()
	if signal, ok := f.text[name]; ok {
		return signal
	}
	signal := ui.NewSignal(fallback)
	f.text[name] = signal
	f.textDefault[name] = fallback
	return signal
}

// Check returns the signal of one checkbox field, seeded with fallback on first
// use.
func (f *genuiFormState) Check(name string, fallback bool) *ui.Signal[bool] {
	f.mu.Lock()
	defer f.mu.Unlock()
	if signal, ok := f.check[name]; ok {
		return signal
	}
	signal := ui.NewSignal(fallback)
	f.check[name] = signal
	f.checkDefault[name] = fallback
	return signal
}

// Reset gives every field back the value it was seeded with, so a form whose
// submit the host took stands empty again and ready for the next note.
func (f *genuiFormState) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for name, signal := range f.text {
		if want := f.textDefault[name]; signal.Peek() != want {
			signal.Set(want)
		}
	}
	for name, signal := range f.check {
		if want := f.checkDefault[name]; signal.Peek() != want {
			signal.Set(want)
		}
	}
}

// ResetForm clears the drafts of one form node back to the values it was
// seeded with. A node the artifact does not hold is left alone.
func (st *genuiArtifactState) ResetForm(nodeID string) {
	st.mu.Lock()
	form, ok := st.forms[nodeID]
	st.mu.Unlock()
	if !ok {
		return
	}
	form.Reset()
}

// Values reads every field of node from its signals, falling back to the
// declared default for a field that has not been touched yet.
func (f *genuiFormState) Values(node *pluginui.Node) map[string]string {
	values := make(map[string]string, len(node.Props.Fields))
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, field := range node.Props.Fields {
		if field.Kind == pluginui.FieldCheckbox {
			if signal, ok := f.check[field.Name]; ok {
				values[field.Name] = strconv.FormatBool(signal.Peek())
				continue
			}
			values[field.Name] = strconv.FormatBool(formFieldDefault(field) == "true")
			continue
		}
		if signal, ok := f.text[field.Name]; ok {
			values[field.Name] = signal.Peek()
			continue
		}
		values[field.Name] = formFieldDefault(field)
	}
	return values
}

// formFieldDefault is the value a field starts with before the user types into
// it: a select falls back to its first option.
func formFieldDefault(field pluginui.Field) string {
	if field.Value != "" {
		return field.Value
	}
	if field.Kind == pluginui.FieldSelect && len(field.Options) > 0 {
		return field.Options[0].Value
	}
	return ""
}

// Tabs returns the active-index signal of one tabs node, seeded with fallback on
// first use. A tabs node owns exactly one ui.Signal[int] for its whole life.
func (st *genuiArtifactState) Tabs(nodeID string, fallback int) *ui.Signal[int] {
	st.mu.Lock()
	defer st.mu.Unlock()
	signal, ok := st.tabs[nodeID]
	if !ok {
		signal = ui.NewSignal(fallback)
		st.tabs[nodeID] = signal
	}
	return signal
}

// Begin takes the optimistic in-flight lock of one action scope. It reports
// false when the scope is already locked, which is how a double submit is
// dropped before it reaches the host.
func (st *genuiArtifactState) Begin(scope string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, locked := st.pending[scope]; locked {
		return false
	}
	st.pending[scope] = struct{}{}
	return true
}

// End releases the optimistic in-flight lock of one action scope.
func (st *genuiArtifactState) End(scope string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.pending, scope)
}

// Pending reports whether one action scope is currently in flight.
func (st *genuiArtifactState) Pending(scope string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	_, locked := st.pending[scope]
	return locked
}

// MarkDecided records the decision the user took on one approval, so the card
// keeps showing the result while the host is still applying the patch.
func (st *genuiArtifactState) MarkDecided(approvalID string, status protocol.ApprovalStatus) {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.pending, genuiApprovalScope(approvalID))
	st.decisions[approvalID] = status
}

// Decision returns the decision already taken on one approval.
func (st *genuiArtifactState) Decision(approvalID string) (protocol.ApprovalStatus, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	status, ok := st.decisions[approvalID]
	return status, ok
}

// ClearDecision drops the local decision of one approval and frees its
// in-flight lock. The host's status is the authority again, so the renderer
// falls back to it and the buttons accept a retry. It is called when a new
// revision reports a decided status and when a dispatch fails, which is what
// keeps a failed click from freezing the card.
func (st *genuiArtifactState) ClearDecision(approvalID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.decisions, approvalID)
	delete(st.pending, genuiApprovalScope(approvalID))
}

// prune drops the state of every node the new revision no longer contains.
func (st *genuiArtifactState) prune(live map[string]bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for id := range st.forms {
		if !live[id] {
			delete(st.forms, id)
		}
	}
	for id := range st.tabs {
		if !live[id] {
			delete(st.tabs, id)
		}
	}
	for id := range st.decisions {
		if !live[id] {
			delete(st.decisions, id)
		}
	}
	for scope := range st.pending {
		_, id, found := strings.Cut(scope, ":")
		if !found || !live[id] {
			delete(st.pending, scope)
		}
	}
}

// genuiClickScope is the optimistic lock scope of one button click.
func genuiClickScope(nodeID string) string {
	return "click:" + nodeID
}

// genuiFormScope is the optimistic lock scope of one form submission.
func genuiFormScope(nodeID string) string {
	return "form:" + nodeID
}

// genuiApprovalScope is the optimistic lock scope of one approval card.
func genuiApprovalScope(approvalID string) string {
	return "approval:" + strings.TrimSpace(approvalID)
}

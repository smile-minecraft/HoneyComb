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
type genuiFormState struct {
	text  map[string]*ui.Signal[string]
	check map[string]*ui.Signal[bool]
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
			text:  map[string]*ui.Signal[string]{},
			check: map[string]*ui.Signal[bool]{},
		}
		st.forms[node.ID] = form
	}
	return form
}

// Text returns the signal of one text field, seeded with fallback on first use.
func (f *genuiFormState) Text(name, fallback string) *ui.Signal[string] {
	if signal, ok := f.text[name]; ok {
		return signal
	}
	signal := ui.NewSignal(fallback)
	f.text[name] = signal
	return signal
}

// Check returns the signal of one checkbox field, seeded with fallback on first
// use.
func (f *genuiFormState) Check(name string, fallback bool) *ui.Signal[bool] {
	if signal, ok := f.check[name]; ok {
		return signal
	}
	signal := ui.NewSignal(fallback)
	f.check[name] = signal
	return signal
}

// Values reads every field of node from its signals, falling back to the
// declared default for a field that has not been touched yet.
func (f *genuiFormState) Values(node *pluginui.Node) map[string]string {
	values := make(map[string]string, len(node.Props.Fields))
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

// genuiApprovalScope is the optimistic lock scope of one approval card.
func genuiApprovalScope(approvalID string) string {
	return "approval:" + strings.TrimSpace(approvalID)
}

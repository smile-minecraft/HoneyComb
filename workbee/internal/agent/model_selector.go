package agent

import (
	"fmt"
	"sync"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// ModelSelector lets one WorkBee session pick any model the imported
// subscription catalog declares, including Magpie group/* models.
//
// The catalog stays the single source of truth: every Select resolves the
// model ID against the plans the catalog holds at that moment, so a later
// import or Magpie discovery is visible to the next selection.
type ModelSelector struct {
	catalog *llm.SubscriptionCatalog

	mu       sync.RWMutex
	model    llm.ModelDescriptor
	client   llm.Client
	selected bool
}

// NewModelSelector returns a selector over catalog. A nil catalog is rejected
// because a selector without subscriptions can never resolve a model.
func NewModelSelector(catalog *llm.SubscriptionCatalog) (*ModelSelector, error) {
	if catalog == nil {
		return nil, fmt.Errorf("%w: a subscription catalog is required", ErrInvalidConfig)
	}
	return &ModelSelector{catalog: catalog}, nil
}

// Plans lists every imported subscription, enabled or not.
func (s *ModelSelector) Plans() []llm.SubscriptionPlan {
	if s == nil || s.catalog == nil {
		return nil
	}
	return s.catalog.Plans()
}

// Models lists every model the enabled subscriptions expose.
func (s *ModelSelector) Models() []llm.ModelDescriptor {
	if s == nil || s.catalog == nil {
		return nil
	}
	return s.catalog.Models()
}

// Select validates modelID against the catalog, builds the client of the
// subscription that offers it and makes both the current selection. Unknown
// or disabled models fail without changing the selection.
func (s *ModelSelector) Select(modelID string) (llm.ModelDescriptor, llm.Client, error) {
	if s == nil || s.catalog == nil {
		return llm.ModelDescriptor{}, nil, fmt.Errorf("%w: a subscription catalog is required", ErrInvalidConfig)
	}
	client, model, err := s.catalog.ClientForModel(modelID, nil)
	if err != nil {
		return llm.ModelDescriptor{}, nil, fmt.Errorf("%w: select model %q: %w", ErrInvalidConfig, modelID, err)
	}
	s.mu.Lock()
	s.model = model
	s.client = client
	s.selected = true
	s.mu.Unlock()
	return model, client, nil
}

// Current reports the descriptor and client of the last successful Select.
func (s *ModelSelector) Current() (llm.ModelDescriptor, llm.Client, bool) {
	if s == nil {
		return llm.ModelDescriptor{}, nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.selected {
		return llm.ModelDescriptor{}, nil, false
	}
	return s.model, s.client, true
}

// Apply returns base with Model and LLM bound to the current selection so the
// caller can start a session on it.
func (s *ModelSelector) Apply(base Config) (Config, error) {
	model, client, ok := s.Current()
	if !ok {
		return Config{}, fmt.Errorf("%w: no model is selected", ErrInvalidConfig)
	}
	base.Model = model.ID
	base.LLM = client
	if base.Catalog == nil {
		base.Catalog = s.catalog
	}
	return base, nil
}

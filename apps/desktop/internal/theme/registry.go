package theme

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Update is delivered to every subscriber after an applied theme change.
type Update struct {
	Entry      ThemeEntry
	Palette    *Palette
	Generation uint64
}

// RegistryOptions configures a new Registry.
type RegistryOptions struct {
	// Entries adds discovered themes alongside the built-in presets.
	Entries []ThemeEntry
	// PreserveHoneyAccent pins AccentHoney to the baseline amber for parsed
	// themes.
	PreserveHoneyAccent bool
	// InitialThemeID selects the first theme; empty picks Midnight Plum Dark.
	InitialThemeID string
}

// Registry owns the active theme and fans out hot-swap notifications.
//
// Readers on the render path call Current and never take a lock: the active
// palette is published through an atomic pointer, so a frame sees either the
// previous or the next palette, never a torn one. Writers serialize on mu and
// apply overrides, accent pinning and theme switches through a single publish
// step.
type Registry struct {
	mu sync.Mutex

	palette    atomic.Pointer[Palette]
	entry      atomic.Pointer[ThemeEntry]
	generation atomic.Uint64

	catalog             map[string]ThemeEntry
	order               []string
	overrides           map[string]string
	preserveHoneyAccent bool
	accentToken         string
	activeID            string

	subs    map[uint64]chan Update
	nextSub uint64
}

// NewRegistry builds a registry preloaded with the built-in presets.
func NewRegistry(opts RegistryOptions) (*Registry, error) {
	registry := &Registry{
		catalog:             map[string]ThemeEntry{},
		overrides:           map[string]string{},
		preserveHoneyAccent: opts.PreserveHoneyAccent,
		subs:                map[uint64]chan Update{},
	}
	for _, preset := range BuiltinPresets() {
		registry.catalog[preset.Entry.ID] = preset.Entry
		registry.order = append(registry.order, preset.Entry.ID)
	}
	if err := registry.Register(opts.Entries...); err != nil {
		return nil, err
	}
	initial := strings.TrimSpace(opts.InitialThemeID)
	if initial == "" {
		initial = PresetMidnightPlumDarkID
	}
	if err := registry.Apply(initial); err != nil {
		return nil, err
	}
	return registry, nil
}

// Register adds discovered theme entries to the catalog.
func (r *Registry) Register(entries ...ThemeEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, entry := range entries {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			return fmt.Errorf("theme: entry %q has an empty id", entry.Name)
		}
		if _, exists := r.catalog[id]; exists {
			return fmt.Errorf("theme: duplicate theme id %q", id)
		}
		entry.ID = id
		if strings.TrimSpace(entry.Name) == "" {
			entry.Name = id
		}
		r.catalog[id] = entry
		r.order = append(r.order, id)
	}
	return nil
}

// List returns every known theme in registration order.
func (r *Registry) List() []ThemeEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ThemeEntry, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.catalog[id])
	}
	return out
}

// Current returns the active palette. It is safe to call from any goroutine and
// never blocks on the registry mutex.
func (r *Registry) Current() *Palette {
	return r.palette.Load()
}

// Active returns the metadata of the active theme.
func (r *Registry) Active() ThemeEntry {
	entry := r.entry.Load()
	if entry == nil {
		return ThemeEntry{}
	}
	return *entry
}

// Generation counts published palette changes.
func (r *Registry) Generation() uint64 {
	return r.generation.Load()
}

// Apply switches the active theme by ID and notifies subscribers.
func (r *Registry) Apply(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.applyLocked(id)
}

// ApplyOverrides replaces the palette override set and republishes the active
// theme. Passing an empty map clears every override.
func (r *Registry) ApplyOverrides(overrides map[string]string) error {
	normalized, err := normalizeOverrides(overrides)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	previous := r.overrides
	r.overrides = normalized
	if err := r.applyLocked(r.activeID); err != nil {
		r.overrides = previous
		return err
	}
	return nil
}

// SetAccentToken follows a colour from the active palette across theme changes.
func (r *Registry) SetAccentToken(token string) error {
	switch token {
	case "", "accentBot", "statusReview", "statusSuccess", "signalRed":
	default:
		if !strings.HasPrefix(token, "#") || len(token) != 7 {
			return fmt.Errorf("theme: unknown accent %q", token)
		}
		if _, ok := normalizeColor(token); !ok {
			return fmt.Errorf("theme: invalid accent %q", token)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	previous := r.accentToken
	r.accentToken = token
	if err := r.applyLocked(r.activeID); err != nil {
		r.accentToken = previous
		return err
	}
	return nil
}

// SetPreserveHoneyAccent pins or releases the honey accent and republishes.
//
// Built-in presets always ship the baseline honey accent, so the flag changes
// parsed themes only. The previous value is restored when republishing fails.
func (r *Registry) SetPreserveHoneyAccent(enabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	previous := r.preserveHoneyAccent
	r.preserveHoneyAccent = enabled
	if err := r.applyLocked(r.activeID); err != nil {
		r.preserveHoneyAccent = previous
		return err
	}
	return nil
}

// Subscribe returns a channel that receives every subsequent theme change.
//
// Delivery is coalescing and non-blocking: each subscriber holds a one-element
// buffer, so a slow consumer always wakes up with the newest palette instead of
// blocking the publisher. The channel closes once ctx is done.
func (r *Registry) Subscribe(ctx context.Context) <-chan Update {
	channel := make(chan Update, 1)
	r.mu.Lock()
	id := r.nextSub
	r.nextSub++
	r.subs[id] = channel
	r.mu.Unlock()
	if ctx != nil {
		go func() {
			<-ctx.Done()
			r.mu.Lock()
			if existing, ok := r.subs[id]; ok {
				delete(r.subs, id)
				close(existing)
			}
			r.mu.Unlock()
		}()
	}
	return channel
}

// applyLocked resolves and publishes a theme; the caller holds the mutex.
func (r *Registry) applyLocked(id string) error {
	key := strings.TrimSpace(id)
	if key == "" {
		return fmt.Errorf("theme: empty theme id")
	}
	entry, ok := r.catalog[key]
	if !ok {
		return fmt.Errorf("theme: unknown theme id %q", id)
	}
	palette, err := r.buildPaletteLocked(entry)
	if err != nil {
		return err
	}
	r.activeID = key
	r.publishLocked(entry, palette)
	return nil
}

// buildPaletteLocked produces a fresh palette for entry with overrides applied.
func (r *Registry) buildPaletteLocked(entry ThemeEntry) (*Palette, error) {
	var palette *Palette
	if entry.Source == SourcePreset {
		builtin, ok := BuiltinPalette(entry.ID)
		if !ok {
			return nil, fmt.Errorf("theme: preset %q has no palette", entry.ID)
		}
		palette = builtin
	} else {
		if strings.TrimSpace(entry.Path) == "" {
			return nil, fmt.Errorf("theme: entry %q has no source path", entry.ID)
		}
		result, err := ParseFile(entry.Path, ParseOptions{
			Root:                entry.Root,
			PreserveHoneyAccent: r.preserveHoneyAccent,
		})
		if err != nil {
			return nil, err
		}
		palette = result.Palette
	}
	for name, value := range r.overrides {
		if err := palette.SetToken(name, value); err != nil {
			return nil, err
		}
	}
	if !r.preserveHoneyAccent && r.accentToken != "" {
		if strings.HasPrefix(r.accentToken, "#") {
			palette.AccentHoney = r.accentToken
		} else if color, ok := palette.tokenField(r.accentToken); ok {
			palette.AccentHoney = *color
		}
	}
	return palette, nil
}

// publishLocked swaps the active palette and wakes every subscriber.
func (r *Registry) publishLocked(entry ThemeEntry, palette *Palette) {
	storedEntry := entry
	r.entry.Store(&storedEntry)
	r.palette.Store(palette)
	update := Update{
		Entry:      entry,
		Palette:    palette,
		Generation: r.generation.Add(1),
	}
	for _, channel := range r.subs {
		select {
		case channel <- update:
		default:
			select {
			case <-channel:
			default:
			}
			select {
			case channel <- update:
			default:
			}
		}
	}
}

// subscriberCount reports how many live subscriptions exist.
func (r *Registry) subscriberCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.subs)
}

// normalizeOverrides validates override names and colours up front.
func normalizeOverrides(overrides map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(overrides))
	if len(overrides) == 0 {
		return out, nil
	}
	probe := &Palette{}
	names := make([]string, 0, len(overrides))
	for name := range overrides {
		names = append(names, name)
	}
	sort.Strings(names)
	seen := make(map[string]string, len(names))
	for _, name := range names {
		if _, ok := probe.tokenField(name); !ok {
			return nil, fmt.Errorf("theme: unknown palette token %q", name)
		}
		key := normalizeTokenName(name)
		if prior, duplicate := seen[key]; duplicate {
			return nil, fmt.Errorf("theme: conflicting overrides for token %q and %q", prior, name)
		}
		seen[key] = name
		if _, ok := normalizeColor(overrides[name]); !ok {
			return nil, fmt.Errorf("theme: invalid colour %q for token %q", overrides[name], name)
		}
		out[name] = overrides[name]
	}
	return out, nil
}

package deck

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Surface identifiers of the eight built-in surfaces.
const (
	SurfaceIDBrowser     = "browser"
	SurfaceIDTerminal    = "terminal"
	SurfaceIDFiles       = "files"
	SurfaceIDDiff        = "diff"
	SurfaceIDPullRequest = "pullRequest"
	SurfaceIDLinkedItems = "linkedItems"
	SurfaceIDDevice      = "device"
	SurfaceIDSideChat    = "sideChat"
)

// Surface kind errors and menu errors.
var (
	ErrInvalidSurfaceContribution = errors.New("deck: invalid surface contribution")
	ErrDuplicateSurfaceID         = errors.New("deck: duplicate surface id")
	ErrShortcutConflict           = errors.New("deck: surface shortcut conflict")
	ErrInvalidShortcut            = errors.New("deck: invalid surface shortcut")
	ErrUnknownSurface             = errors.New("deck: unknown surface")
	ErrUnknownShortcut            = errors.New("deck: unknown surface shortcut")
	ErrUnsafePreviewPath          = errors.New("deck: unsafe webview preview path")
)

// SurfaceKind classifies a surface that can be opened from the overlay menu.
type SurfaceKind string

const (
	SurfaceBrowser     SurfaceKind = "browser"
	SurfaceTerminal    SurfaceKind = "terminal"
	SurfaceFiles       SurfaceKind = "files"
	SurfaceDiff        SurfaceKind = "diff"
	SurfacePullRequest SurfaceKind = "pullRequest"
	SurfaceLinkedItems SurfaceKind = "linkedItems"
	SurfaceDevice      SurfaceKind = "device"
	SurfaceSideChat    SurfaceKind = "sideChat"
	SurfacePlugin      SurfaceKind = "plugin"
)

// SurfaceEntry is one row of the "+ Open a surface" overlay menu. Icon is the
// key of a monochrome line-art SVG asset and Shortcut is the keycap rendered on
// the row; both colours are semantic token keys, never literal values.
type SurfaceEntry struct {
	ID             string
	Kind           SurfaceKind
	Title          string
	Icon           IconKey
	Shortcut       string
	Plugin         bool
	WebviewPreview string
	IconToken      TokenKey
	KeycapToken    TokenKey
}

// SurfaceMenu is the state model of the "+ Open a surface" overlay menu: eight
// built-in surfaces plus any plugin-contributed surfaces mounted at runtime.
type SurfaceMenu struct {
	order    []string
	entries  map[string]SurfaceEntry
	bindings map[string]string
}

// NewSurfaceMenu builds the overlay menu holding the eight built-in surfaces.
func NewSurfaceMenu() *SurfaceMenu {
	menu := &SurfaceMenu{
		entries:  make(map[string]SurfaceEntry),
		bindings: make(map[string]string),
	}
	for _, entry := range builtinSurfaces() {
		menu.order = append(menu.order, entry.ID)
		menu.entries[entry.ID] = entry
		menu.bindings[strings.ToLower(entry.Shortcut)] = entry.ID
	}
	return menu
}

// builtinSurfaces lists the built-in surfaces in menu order.
func builtinSurfaces() []SurfaceEntry {
	return []SurfaceEntry{
		builtinSurface(SurfaceIDBrowser, SurfaceBrowser, "Browser", IconBrowser, "B"),
		builtinSurface(SurfaceIDTerminal, SurfaceTerminal, "Terminal", IconTerminal, "T"),
		builtinSurface(SurfaceIDFiles, SurfaceFiles, "Files", IconFiles, "F"),
		builtinSurface(SurfaceIDDiff, SurfaceDiff, "Diff", IconDiff, "D"),
		builtinSurface(SurfaceIDPullRequest, SurfacePullRequest, "Pull request", IconPullRequest, "P"),
		builtinSurface(SurfaceIDLinkedItems, SurfaceLinkedItems, "Linked items", IconLinkedItems, "L"),
		builtinSurface(SurfaceIDDevice, SurfaceDevice, "Device", IconDevice, "M"),
		builtinSurface(SurfaceIDSideChat, SurfaceSideChat, "Side chat", IconSideChat, "S"),
	}
}

func builtinSurface(id string, kind SurfaceKind, title string, icon IconKey, shortcut string) SurfaceEntry {
	return SurfaceEntry{
		ID:          id,
		Kind:        kind,
		Title:       title,
		Icon:        icon,
		Shortcut:    shortcut,
		IconToken:   TokenSurfaceIconStroke,
		KeycapToken: TokenSurfaceKeycap,
	}
}

// Entry looks up a surface by id.
func (m *SurfaceMenu) Entry(id string) (SurfaceEntry, bool) {
	entry, ok := m.entries[id]
	return entry, ok
}

// Entries returns every menu row in display order: built-ins first, then
// plugin surfaces in mount order.
func (m *SurfaceMenu) Entries() []SurfaceEntry {
	out := make([]SurfaceEntry, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.entries[id])
	}
	return out
}

// Len returns the number of surfaces in the menu.
func (m *SurfaceMenu) Len() int { return len(m.order) }

// Trigger opens the surface bound to a keycap, normalising case so both "b" and
// "B" reach the Browser row and both "cmd+shift+h" and "CMD+SHIFT+H" reach a
// plugin chord binding.
func (m *SurfaceMenu) Trigger(keycap string) (SurfaceEntry, error) {
	binding, err := normalizeBinding(keycap)
	if err != nil || binding == "" {
		return SurfaceEntry{}, fmt.Errorf("%w: %q", ErrUnknownShortcut, keycap)
	}
	id, ok := m.bindings[binding]
	if !ok {
		return SurfaceEntry{}, fmt.Errorf("%w: %q", ErrUnknownShortcut, binding)
	}
	return m.entries[id], nil
}

// MountPlugin registers a plugin-contributed surface. It rejects invalid
// contributions, duplicate ids, keycaps already bound to another surface, and
// webview preview paths that could escape the plugin asset root. A rejected
// contribution leaves the menu unchanged.
func (m *SurfaceMenu) MountPlugin(c protocol.PluginSurfaceContribution) error {
	if err := c.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSurfaceContribution, err)
	}
	id := strings.TrimSpace(c.ID)
	if _, exists := m.entries[id]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateSurfaceID, id)
	}
	binding, err := normalizeBinding(c.Shortcut)
	if err != nil {
		return fmt.Errorf("surface %s: %w", id, err)
	}
	if binding != "" {
		if owner, taken := m.bindings[binding]; taken {
			return fmt.Errorf("%w: %q is already bound to %s", ErrShortcutConflict, binding, owner)
		}
	}
	preview, err := SafePreviewPath(c.WebviewPreview)
	if err != nil {
		return fmt.Errorf("surface %s: %w", id, err)
	}
	icon := IconKey(strings.TrimSpace(c.Icon))
	if icon == "" {
		icon = IconPlugin
	}
	entry := SurfaceEntry{
		ID:             id,
		Kind:           SurfacePlugin,
		Title:          strings.TrimSpace(c.Title),
		Icon:           icon,
		Shortcut:       binding,
		Plugin:         true,
		WebviewPreview: preview,
		IconToken:      TokenSurfaceIconStroke,
		KeycapToken:    TokenSurfaceKeycap,
	}
	m.order = append(m.order, id)
	m.entries[id] = entry
	if binding != "" {
		m.bindings[binding] = id
	}
	return nil
}

// normalizeBinding canonicalises a surface keybinding for conflict detection.
// Bindings are trimmed and lower-cased so "B", "b", and " B " share one binding;
// chord bindings such as "cmd+shift+h" keep their '+' separators. An empty
// binding means "no keybinding".
func normalizeBinding(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	for _, r := range trimmed {
		if r < 0x20 || r > 0x7e {
			return "", fmt.Errorf("%w: %q must be printable ASCII", ErrInvalidShortcut, raw)
		}
	}
	for _, chord := range strings.Split(trimmed, "+") {
		if strings.TrimSpace(chord) == "" {
			return "", fmt.Errorf("%w: %q has an empty chord segment", ErrInvalidShortcut, raw)
		}
	}
	return strings.ToLower(trimmed), nil
}

// SafePreviewPath validates a plugin webview preview path. Paths must stay
// inside the plugin asset root: absolute paths, drive or scheme prefixes,
// control characters, and parent-directory traversal are rejected. An empty
// path means the surface renders no webview preview.
func SafePreviewPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("%w: %q is absolute", ErrUnsafePreviewPath, raw)
	}
	if strings.ContainsRune(normalized, ':') {
		return "", fmt.Errorf("%w: %q carries a drive or scheme prefix", ErrUnsafePreviewPath, raw)
	}
	for _, r := range normalized {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: %q contains a control character", ErrUnsafePreviewPath, raw)
		}
	}
	segments := strings.Split(normalized, "/")
	clean := make([]string, 0, len(segments))
	for _, segment := range segments {
		switch segment {
		case "", ".":
			continue
		case "..":
			return "", fmt.Errorf("%w: %q traverses to a parent directory", ErrUnsafePreviewPath, raw)
		default:
			clean = append(clean, segment)
		}
	}
	if len(clean) == 0 {
		return "", fmt.Errorf("%w: %q does not name an asset", ErrUnsafePreviewPath, raw)
	}
	return strings.Join(clean, "/"), nil
}

// Browser viewport errors.
var (
	ErrUnsafeBrowserURL       = errors.New("deck: unsupported browser url")
	ErrUnknownBrowserViewport = errors.New("deck: unknown browser viewport")
)

// defaultBrowserURL is the placeholder shown before the first navigation.
const defaultBrowserURL = "about:blank"

// BrowserViewport selects the responsive viewport preset of the preview.
type BrowserViewport string

const (
	BrowserViewportDesktop BrowserViewport = "desktop"
	BrowserViewportTablet  BrowserViewport = "tablet"
	BrowserViewportMobile  BrowserViewport = "mobile"
)

// BrowserViewportValues returns every defined viewport preset.
func BrowserViewportValues() []BrowserViewport {
	return []BrowserViewport{BrowserViewportDesktop, BrowserViewportTablet, BrowserViewportMobile}
}

// IsValid reports whether v is a defined viewport preset.
func (v BrowserViewport) IsValid() bool {
	return v == BrowserViewportDesktop || v == BrowserViewportTablet || v == BrowserViewportMobile
}

// BrowserState is the state model of the built-in browser preview surface.
type BrowserState struct {
	url      string
	viewport BrowserViewport
	reloads  int
}

// NewBrowserState builds a preview pointed at about:blank in a desktop viewport.
func NewBrowserState() *BrowserState {
	return &BrowserState{url: defaultBrowserURL, viewport: BrowserViewportDesktop}
}

// URL returns the previewed address.
func (b *BrowserState) URL() string { return b.url }

// Viewport returns the active viewport preset.
func (b *BrowserState) Viewport() BrowserViewport { return b.viewport }

// Reloads returns how many times the preview has been reloaded.
func (b *BrowserState) Reloads() int { return b.reloads }

// Navigate points the preview at a new address. Only http and https URLs, plus
// the about:blank placeholder, are accepted so a preview cannot jump to script,
// data, or local-file schemes.
func (b *BrowserState) Navigate(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("%w: empty url", ErrUnsafeBrowserURL)
	}
	if trimmed == defaultBrowserURL {
		b.url = trimmed
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: %q", ErrUnsafeBrowserURL, raw)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: %q", ErrUnsafeBrowserURL, raw)
	}
	if parsed.Host == "" {
		return fmt.Errorf("%w: %q", ErrUnsafeBrowserURL, raw)
	}
	b.url = trimmed
	return nil
}

// Reload re-issues the current navigation and returns the reload counter.
func (b *BrowserState) Reload() int {
	b.reloads++
	return b.reloads
}

// SetViewport switches the responsive viewport preset.
func (b *BrowserState) SetViewport(viewport BrowserViewport) error {
	if !viewport.IsValid() {
		return fmt.Errorf("%w: %q", ErrUnknownBrowserViewport, string(viewport))
	}
	b.viewport = viewport
	return nil
}

// Terminal surface errors.
var (
	ErrInvalidTerminalSize   = errors.New("deck: invalid terminal size")
	ErrInvalidTerminalBuffer = errors.New("deck: invalid terminal scrollback size")
	ErrTerminalExited        = errors.New("deck: terminal has exited")
)

// Terminal geometry and scrollback defaults.
const (
	DefaultTerminalColumns     = 80
	DefaultTerminalRows        = 24
	DefaultTerminalBufferBytes = 64 * 1024
)

// TerminalStatus reports whether the shell process is still running.
type TerminalStatus string

const (
	TerminalStatusRunning TerminalStatus = "running"
	TerminalStatusExited  TerminalStatus = "exited"
)

// TerminalState is the state model of the native terminal surface: a ring
// output buffer plus geometry and exit status.
type TerminalState struct {
	mu       sync.Mutex
	cols     int
	rows     int
	capacity int
	buffer   []byte
	total    int
	exited   bool
	exitCode int
}

// NewTerminalState builds a terminal of cols by rows. Non-positive geometry
// falls back to the 80x24 default.
func NewTerminalState(cols, rows int) *TerminalState {
	if cols < 1 {
		cols = DefaultTerminalColumns
	}
	if rows < 1 {
		rows = DefaultTerminalRows
	}
	return &TerminalState{
		cols:     cols,
		rows:     rows,
		capacity: DefaultTerminalBufferBytes,
	}
}

// Write appends process output to the ring buffer, dropping the oldest bytes
// once the scrollback limit is reached. It implements io.Writer so a PTY reader
// can stream straight into the state model.
func (t *TerminalState) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited {
		return 0, ErrTerminalExited
	}
	if len(p) == 0 {
		return 0, nil
	}
	t.total += len(p)
	t.buffer = append(t.buffer, p...)
	if capacity := t.terminalCapacity(); len(t.buffer) > capacity {
		over := len(t.buffer) - capacity
		copied := copy(t.buffer, t.buffer[over:])
		t.buffer = t.buffer[:copied]
	}
	return len(p), nil
}

// Output returns a copy of the buffered output.
func (t *TerminalState) Output() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]byte(nil), t.buffer...)
}

// TotalWritten returns how many bytes the process produced, including bytes
// already evicted from the ring buffer.
func (t *TerminalState) TotalWritten() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.total
}

// Resize updates the terminal geometry.
func (t *TerminalState) Resize(cols, rows int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited {
		return ErrTerminalExited
	}
	if cols < 1 || rows < 1 {
		return fmt.Errorf("%w: %dx%d", ErrInvalidTerminalSize, cols, rows)
	}
	t.cols = cols
	t.rows = rows
	return nil
}

// Cols returns the terminal width in columns.
func (t *TerminalState) Cols() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cols
}

// Rows returns the terminal height in rows.
func (t *TerminalState) Rows() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rows
}

// SetScrollback sets the ring buffer capacity in bytes and immediately trims
// the buffer to the new size.
func (t *TerminalState) SetScrollback(capacity int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if capacity < 1 {
		return fmt.Errorf("%w: %d", ErrInvalidTerminalBuffer, capacity)
	}
	t.capacity = capacity
	if len(t.buffer) > capacity {
		over := len(t.buffer) - capacity
		copied := copy(t.buffer, t.buffer[over:])
		t.buffer = t.buffer[:copied]
	}
	return nil
}

// Exit records the process exit code. Later calls keep the first recorded code.
func (t *TerminalState) Exit(code int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited {
		return
	}
	t.exited = true
	t.exitCode = code
}

// Exited reports whether the process has exited.
func (t *TerminalState) Exited() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.exited
}

// ExitCode returns the recorded exit code and whether the process exited.
func (t *TerminalState) ExitCode() (int, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.exitCode, t.exited
}

// Status returns the running or exited status.
func (t *TerminalState) Status() TerminalStatus {
	if t.Exited() {
		return TerminalStatusExited
	}
	return TerminalStatusRunning
}

func (t *TerminalState) terminalCapacity() int {
	if t.capacity < 1 {
		t.capacity = DefaultTerminalBufferBytes
	}
	return t.capacity
}

// Pull request review errors.
var (
	ErrInvalidPullRequest     = errors.New("deck: invalid pull request")
	ErrPullRequestUnavailable = errors.New("deck: no pull request is loaded")
	ErrPullRequestClosed      = errors.New("deck: pull request is closed")
	ErrPullRequestNotApproved = errors.New("deck: pull request requires an approval before merge")
)

// PullRequestStatus is the review status of the reviewed pull request.
type PullRequestStatus string

const (
	// PullRequestNone means no pull request is loaded.
	PullRequestNone PullRequestStatus = ""
	// PullRequestOpen is awaiting review.
	PullRequestOpen PullRequestStatus = "open"
	// PullRequestApproved has at least one approval and no pending change request.
	PullRequestApproved PullRequestStatus = "approved"
	// PullRequestMerged has been merged.
	PullRequestMerged PullRequestStatus = "merged"
	// PullRequestClosed has been closed without merging.
	PullRequestClosed PullRequestStatus = "closed"
)

// PullRequestActionKind is the action emitted towards the pull request service.
type PullRequestActionKind string

const (
	PullRequestActionApprove        PullRequestActionKind = "approve"
	PullRequestActionRequestChanges PullRequestActionKind = "requestChanges"
	PullRequestActionMerge          PullRequestActionKind = "merge"
	PullRequestActionClose          PullRequestActionKind = "close"
)

// PullRequestAction is one emitted review action. The deck records the action
// and leaves transport to the caller.
type PullRequestAction struct {
	Kind   PullRequestActionKind
	Number int
	Title  string
}

// PullRequestState is the state model of the pull request review surface.
type PullRequestState struct {
	number           int
	title            string
	status           PullRequestStatus
	approvals        int
	changesRequested bool
	actions          []PullRequestAction
}

// NewPullRequestState builds a review surface for one pull request.
func NewPullRequestState(number int, title string) (*PullRequestState, error) {
	state := &PullRequestState{}
	if err := state.Load(number, title); err != nil {
		return nil, err
	}
	return state, nil
}

// Load replaces the reviewed pull request and resets the review state.
func (s *PullRequestState) Load(number int, title string) error {
	if number < 1 {
		return fmt.Errorf("%w: number must be positive", ErrInvalidPullRequest)
	}
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return fmt.Errorf("%w: title is required", ErrInvalidPullRequest)
	}
	*s = PullRequestState{number: number, title: trimmed, status: PullRequestOpen}
	return nil
}

// Number returns the pull request number.
func (s *PullRequestState) Number() int { return s.number }

// Title returns the pull request title.
func (s *PullRequestState) Title() string { return s.title }

// Status returns the current review status.
func (s *PullRequestState) Status() PullRequestStatus { return s.status }

// Approvals returns how many approvals were recorded.
func (s *PullRequestState) Approvals() int { return s.approvals }

// ChangesRequested reports whether a change request is pending.
func (s *PullRequestState) ChangesRequested() bool { return s.changesRequested }

// Actions returns a copy of every emitted review action in order.
func (s *PullRequestState) Actions() []PullRequestAction {
	return append([]PullRequestAction(nil), s.actions...)
}

// Approve records an approval and emits the approve action.
func (s *PullRequestState) Approve() error {
	if err := s.requireActive(); err != nil {
		return err
	}
	s.approvals++
	s.changesRequested = false
	s.status = PullRequestApproved
	s.record(PullRequestActionApprove)
	return nil
}

// RequestChanges records a change request, returning the review to open, and
// emits the requestChanges action.
func (s *PullRequestState) RequestChanges() error {
	if err := s.requireActive(); err != nil {
		return err
	}
	s.changesRequested = true
	s.status = PullRequestOpen
	s.record(PullRequestActionRequestChanges)
	return nil
}

// Merge merges an approved pull request and emits the merge action.
func (s *PullRequestState) Merge() error {
	if err := s.requireActive(); err != nil {
		return err
	}
	if s.status != PullRequestApproved || s.changesRequested {
		return fmt.Errorf("%w: #%d", ErrPullRequestNotApproved, s.number)
	}
	s.status = PullRequestMerged
	s.record(PullRequestActionMerge)
	return nil
}

// Close closes the pull request without merging and emits the close action.
func (s *PullRequestState) Close() error {
	if err := s.requireActive(); err != nil {
		return err
	}
	s.status = PullRequestClosed
	s.record(PullRequestActionClose)
	return nil
}

func (s *PullRequestState) requireActive() error {
	switch s.status {
	case PullRequestNone:
		return ErrPullRequestUnavailable
	case PullRequestMerged, PullRequestClosed:
		return fmt.Errorf("%w: #%d is %s", ErrPullRequestClosed, s.number, s.status)
	default:
		return nil
	}
}

func (s *PullRequestState) record(kind PullRequestActionKind) {
	s.actions = append(s.actions, PullRequestAction{Kind: kind, Number: s.number, Title: s.title})
}

// Device surface errors.
var (
	ErrInvalidDeviceApp      = errors.New("deck: device app id is required")
	ErrDeviceNotBooted       = errors.New("deck: device is not booted")
	ErrDeviceHostUnavailable = errors.New("deck: no device host is available")
	ErrDeviceHostFailed      = errors.New("deck: the device host failed")
)

// Device surface reasons. The surface reports one of these while it cannot
// drive a device, so the panel says why instead of showing a phase no host
// ever reached.
const (
	DeviceReasonNoHost   = "No simulator host is connected."
	DeviceReasonNoDevice = "The simulator host reports no device."
)

// Device platform and phase defaults.
const (
	DefaultDevicePlatform = DevicePlatformIOS
	DefaultDeviceName     = "iPhone"
)

// DevicePlatform identifies the device family a device surface mirrors.
type DevicePlatform string

const (
	DevicePlatformIOS     DevicePlatform = "ios"
	DevicePlatformAndroid DevicePlatform = "android"
)

// DevicePlatformValues returns every defined device platform.
func DevicePlatformValues() []DevicePlatform {
	return []DevicePlatform{DevicePlatformIOS, DevicePlatformAndroid}
}

// IsValid reports whether p is a defined device platform.
func (p DevicePlatform) IsValid() bool {
	return p == DevicePlatformIOS || p == DevicePlatformAndroid
}

// DevicePhase is the lifecycle phase of the mirrored device.
type DevicePhase string

const (
	DevicePhaseOffline DevicePhase = "offline"
	DevicePhaseBooted  DevicePhase = "booted"
	DevicePhaseRunning DevicePhase = "running"
)

// DeviceInfo describes one simulator or emulator the host can drive.
type DeviceInfo struct {
	// ID is the identifier the host addresses the device by.
	ID string
	// Name is the display name of the device.
	Name string
	// Platform is the device family the device belongs to.
	Platform DevicePlatform
	// Booted reports whether the device is already powered on.
	Booted bool
}

// DeviceHost is the simulator or emulator runtime the device surface drives.
// The state model owns no device of its own: without a host the surface stays
// offline, keeps its controls disabled and says why it cannot boot, instead of
// showing a booted or running phase nothing reached.
type DeviceHost interface {
	// List returns the devices the host can drive.
	List() ([]DeviceInfo, error)
	// Boot powers a device on.
	Boot(deviceID string) error
	// Shutdown powers a device off.
	Shutdown(deviceID string) error
	// Launch starts an app on a booted device.
	Launch(deviceID, appID string) error
}

// DeviceState is the state model of the device surface.
type DeviceState struct {
	platform DevicePlatform
	name     string
	phase    DevicePhase
	appID    string
	// host drives the device. A nil host leaves the surface offline: every
	// control stays disabled and Reason says why.
	host DeviceHost
	// deviceID is the device of the host the surface mirrors.
	deviceID string
	// reason says why the surface cannot drive a device, or "" when it can.
	reason string
}

// NewDeviceState builds an offline device surface with no host connected.
// Unknown platforms and empty names fall back to the iOS default.
func NewDeviceState(platform DevicePlatform, name string) *DeviceState {
	if !platform.IsValid() {
		platform = DefaultDevicePlatform
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = DefaultDeviceName
	}
	return &DeviceState{
		platform: platform,
		name:     trimmed,
		phase:    DevicePhaseOffline,
		reason:   DeviceReasonNoHost,
	}
}

// SetHost connects the simulator host and reads the devices it can drive. A
// nil host, a host that fails to list its devices, and a host that sees none
// leave the surface offline with a reason the panel shows.
func (d *DeviceState) SetHost(host DeviceHost) error {
	d.host = host
	d.phase = DevicePhaseOffline
	d.appID = ""
	d.deviceID = ""
	if host == nil {
		d.reason = DeviceReasonNoHost
		return fmt.Errorf("%w: %s", ErrDeviceHostUnavailable, d.name)
	}
	devices, err := host.List()
	if err != nil {
		d.reason = DeviceReasonNoHost
		return fmt.Errorf("%w: %s: %w", ErrDeviceHostFailed, d.name, err)
	}
	info, ok := pickDevice(devices)
	if !ok {
		d.reason = DeviceReasonNoDevice
		return fmt.Errorf("%w: %s", ErrDeviceHostUnavailable, d.name)
	}
	d.deviceID = info.ID
	d.reason = ""
	if info.Platform.IsValid() {
		d.platform = info.Platform
	}
	if trimmed := strings.TrimSpace(info.Name); trimmed != "" {
		d.name = trimmed
	}
	if info.Booted {
		d.phase = DevicePhaseBooted
	}
	return nil
}

// pickDevice chooses the device the surface mirrors: the first device already
// booted, else the first one the host can address.
func pickDevice(devices []DeviceInfo) (DeviceInfo, bool) {
	first := -1
	for i, info := range devices {
		if strings.TrimSpace(info.ID) == "" {
			continue
		}
		if info.Booted {
			return info, true
		}
		if first < 0 {
			first = i
		}
	}
	if first < 0 {
		return DeviceInfo{}, false
	}
	return devices[first], true
}

// Platform returns the device platform.
func (d *DeviceState) Platform() DevicePlatform { return d.platform }

// Name returns the device display name.
func (d *DeviceState) Name() string { return d.name }

// Phase returns the lifecycle phase.
func (d *DeviceState) Phase() DevicePhase { return d.phase }

// AppID returns the launched app, or the empty string when no app is running.
func (d *DeviceState) AppID() string { return d.appID }

// DeviceID returns the host device the surface mirrors, or "" when no host
// device is connected.
func (d *DeviceState) DeviceID() string { return d.deviceID }

// Host returns the simulator host the surface drives, or nil when none is
// connected.
func (d *DeviceState) Host() DeviceHost { return d.host }

// Connected reports whether a host device is there to drive.
func (d *DeviceState) Connected() bool { return d.host != nil && d.deviceID != "" }

// Reason says why the surface cannot drive a device, and is empty while it
// can.
func (d *DeviceState) Reason() string {
	if d.Connected() {
		return ""
	}
	if d.reason == "" {
		return DeviceReasonNoHost
	}
	return d.reason
}

// CanBoot reports whether Boot drives a real device right now.
func (d *DeviceState) CanBoot() bool {
	return d.Connected() && d.phase == DevicePhaseOffline
}

// CanShutdown reports whether Shutdown drives a real device right now.
func (d *DeviceState) CanShutdown() bool {
	return d.Connected() && d.phase != DevicePhaseOffline
}

// CanLaunch reports whether Launch drives a real device right now.
func (d *DeviceState) CanLaunch() bool {
	return d.Connected() && d.phase != DevicePhaseOffline
}

// Boot powers the device on through its host. Without a host the surface stays
// offline and returns why. Booting an already booted or running device is a
// no-op.
func (d *DeviceState) Boot() error {
	if err := d.requireHost(); err != nil {
		return err
	}
	if d.phase != DevicePhaseOffline {
		return nil
	}
	if err := d.host.Boot(d.deviceID); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrDeviceHostFailed, d.name, err)
	}
	d.phase = DevicePhaseBooted
	return nil
}

// Shutdown powers the device down through its host and clears the running app.
// A device that is already down is a no-op; a host that fails leaves the state
// as it was and returns why.
func (d *DeviceState) Shutdown() error {
	if err := d.requireHost(); err != nil {
		return err
	}
	if d.phase == DevicePhaseOffline && d.appID == "" {
		return nil
	}
	if err := d.host.Shutdown(d.deviceID); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrDeviceHostFailed, d.name, err)
	}
	d.phase = DevicePhaseOffline
	d.appID = ""
	return nil
}

// Launch starts an app on a booted device through its host. A host that fails
// leaves the running app as it was and returns why.
func (d *DeviceState) Launch(appID string) error {
	if err := d.requireHost(); err != nil {
		return err
	}
	if d.phase == DevicePhaseOffline {
		return fmt.Errorf("%w: %s", ErrDeviceNotBooted, d.name)
	}
	trimmed := strings.TrimSpace(appID)
	if trimmed == "" {
		return fmt.Errorf("%w: %s", ErrInvalidDeviceApp, d.name)
	}
	if err := d.host.Launch(d.deviceID, trimmed); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrDeviceHostFailed, d.name, err)
	}
	d.appID = trimmed
	d.phase = DevicePhaseRunning
	return nil
}

// requireHost reports why the surface cannot drive a device.
func (d *DeviceState) requireHost() error {
	if d.Connected() {
		return nil
	}
	return fmt.Errorf("%w: %s: %s", ErrDeviceHostUnavailable, d.name, d.Reason())
}

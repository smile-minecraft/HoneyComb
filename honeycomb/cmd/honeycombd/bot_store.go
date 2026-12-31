package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Files, folders and limits of the store of the bots this computer holds.
const (
	// botsFileName is the list of the bots the person at this computer
	// created.
	botsFileName = "bots.json"
	// botsDirName holds one folder per bot and nothing else.
	botsDirName = "bots"
	// botWorkspaceDirName is the folder a bot works in, below its own folder.
	botWorkspaceDirName = "workspace"
	// botIDPrefix starts every identifier this daemon minted itself.
	botIDPrefix = "bot-"
	// botDirMode and botFileMode keep a bot, its workspace and the list of
	// every bot to the person who made them.
	botDirMode  = 0o700
	botFileMode = 0o600
	// maxBotIDLength is the longest identifier the store accepts. A caller may
	// pick one, and a short name keeps the folder below the data directory
	// inside the limits of every file system the daemon runs on.
	maxBotIDLength = 64
	// maxBotNameBytes and maxBotTextBytes bound what one bot stores, so that no
	// prompt turns bots.json into a file a read never finishes.
	maxBotNameBytes = 200
	maxBotTextBytes = 64 << 10
	// maxBotOptionCount bounds the agent options one bot picks. An option is a
	// small setting of an agent and the store keeps every pick in bots.json, so
	// a caller can not turn the picks of a bot into an unbounded map.
	maxBotOptionCount = 64
)

var (
	// errBotNotFound reports an identifier the store does not hold.
	errBotNotFound = errors.New("honeycombd: bot not found")
	// errInvalidBotID reports an identifier that could name a folder the store
	// did not make.
	errInvalidBotID = errors.New("honeycombd: invalid bot id")
	// errBotExists reports an identifier another bot already carries.
	errBotExists = errors.New("honeycombd: bot already exists")
	// errBotInvalid reports settings the store refuses: an option of a bot that
	// is named too long or picked too often, so the caller reads an
	// invalid-params answer instead of an internal error.
	errBotInvalid = errors.New("honeycombd: invalid bot settings")
)

// botFile is the on-disk shape of bots.json. A data directory without the file
// holds no bot at all: the daemon ships none, and none is ever seeded.
type botFile struct {
	Bots []client.BotInfo `json:"bots"`
}

// botStore owns the bots the person at this computer created and the folders
// they work in. Every write is persisted through a temporary file, a sync and a
// rename, so a daemon that dies mid-write leaves the previous list behind.
type botStore struct {
	mu sync.Mutex
	// path is bots.json; root is the folder that holds one folder per bot.
	path  string
	root  string
	now   func() time.Time
	state botFile
}

// openBots reads bots.json. A missing file is a data directory without a bot:
// the store answers an empty list and writes nothing, because a bot only ever
// comes from the person who created it.
func openBots(dataDir string, now func() time.Time) (*botStore, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("honeycombd: a data directory is required for the bots")
	}
	if now == nil {
		now = time.Now
	}
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("honeycombd: resolve the data directory of the bots: %w", err)
	}
	store := &botStore{
		path: filepath.Join(dir, botsFileName),
		root: filepath.Join(dir, botsDirName),
		now:  now,
	}
	raw, err := os.ReadFile(store.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("honeycombd: read bots: %w", err)
	}
	// An empty file is a damaged one: a list this daemon wrote is never empty,
	// and taking it for a first start would drop every bot without a word.
	if len(raw) == 0 {
		return nil, fmt.Errorf("honeycombd: bots %s is empty", store.path)
	}
	// The file this daemon writes holds a list of bots and nothing else. Any
	// other shape is damaged: reading `null` or an object without a list as a
	// first start would drop every bot without a word.
	bots, err := decodeBots(raw)
	if err != nil {
		return nil, fmt.Errorf("honeycombd: decode bots %s: %w", store.path, err)
	}
	store.state.Bots = bots
	// An identifier this store would not accept could name a folder it did not
	// make, so a stored one is reported instead of used.
	seen := make(map[string]struct{}, len(store.state.Bots))
	for _, bot := range store.state.Bots {
		if !validBotID(bot.ID) {
			return nil, fmt.Errorf("honeycombd: bots %s holds the bot %q, which is not an id this daemon accepts", store.path, bot.ID)
		}
		if _, duplicate := seen[bot.ID]; duplicate {
			return nil, fmt.Errorf("honeycombd: bots %s holds the bot %q twice", store.path, bot.ID)
		}
		seen[bot.ID] = struct{}{}
	}
	return store, nil
}

// decodeBots reads the list of bots out of the shape this daemon writes: an
// object that holds a list of bots. A document of any other shape is refused, so
// that a damaged file is reported instead of read as a data directory without a
// bot.
func decodeBots(raw []byte) ([]client.BotInfo, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("the file is not a list of bots")
	}
	var envelope struct {
		Bots *json.RawMessage `json:"bots"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, err
	}
	if envelope.Bots == nil {
		return nil, errors.New("the file holds no list of bots")
	}
	list := bytes.TrimSpace(*envelope.Bots)
	if len(list) == 0 || list[0] != '[' {
		return nil, errors.New("the bots of the file are not a list")
	}
	var bots []client.BotInfo
	if err := json.Unmarshal(list, &bots); err != nil {
		return nil, err
	}
	return bots, nil
}

// validBotID reports whether id can name a bot and the folder of that bot. An
// identifier is one a caller picked or one this daemon minted, and it carries no
// separator, no dot and no character that names a folder of its own, so the
// folder below the data directory is always one of the store's making.
func validBotID(id string) bool {
	if id == "" || len(id) > maxBotIDLength {
		return false
	}
	for i, char := range id {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
		case (char == '-' || char == '_') && i > 0:
		default:
			return false
		}
	}
	return true
}

// newBotID mints an identifier that carries no user input.
func newBotID() (string, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("honeycombd: mint a bot id: %w", err)
	}
	return botIDPrefix + hex.EncodeToString(raw), nil
}

// List returns the bots this computer holds, oldest first, and nothing else: a
// data directory without a bot answers an empty list. The filter narrows the
// answer the way bot.list does, and every bot of this store is a native one.
func (s *botStore) List(filter client.BotListParams) []client.BotInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]client.BotInfo, 0, len(s.state.Bots))
	if kind := strings.TrimSpace(filter.Kind); kind != "" && kind != client.BotKindNative {
		return out
	}
	domain := strings.TrimSpace(filter.Domain)
	for _, bot := range s.state.Bots {
		if domain != "" && bot.Domain != domain {
			continue
		}
		if filter.Enabled != nil && bot.Enabled != *filter.Enabled {
			continue
		}
		out = append(out, copyBot(bot))
	}
	return out
}

// Get returns one bot.
func (s *botStore) Get(id string) (client.BotInfo, error) {
	// The identifier is used exactly as the caller wrote it: one with a space in
	// it is refused, never trimmed into the id of another bot.
	if !validBotID(id) {
		return client.BotInfo{}, fmt.Errorf("%w: %q", errInvalidBotID, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return client.BotInfo{}, fmt.Errorf("%w: %s", errBotNotFound, id)
	}
	return copyBot(s.state.Bots[index]), nil
}

// Create stores one bot the person designed and returns it as it was stored. A
// bot without a name is refused: there is no built-in bot it could fall back to.
// The identifier is the one the caller picked, or one this daemon mints when the
// caller named none. No domain is required and none is reserved; the workspace
// of the bot is made by EnsureWorkspace.
func (s *botStore) Create(params client.BotCreateParams) (client.BotInfo, error) {
	name, err := botName(params.Name)
	if err != nil {
		return client.BotInfo{}, err
	}
	// An empty identifier is the one way to ask for one of the daemon's own.
	// Anything else is used exactly as written, so a blank one is refused
	// rather than trimmed into the id of a bot the caller did not name.
	id := params.ID
	if id != "" && !validBotID(id) {
		return client.BotInfo{}, fmt.Errorf("%w: %q", errInvalidBotID, id)
	}
	bot := client.BotInfo{
		Kind:         client.BotKindNative,
		Name:         name,
		Description:  strings.TrimSpace(params.Description),
		Avatar:       strings.TrimSpace(params.Avatar),
		Domain:       strings.TrimSpace(params.Domain),
		SystemPrompt: params.SystemPrompt,
		Agent:        strings.TrimSpace(params.Agent),
		Account:      strings.TrimSpace(params.Account),
		Options:      cloneBotOptions(params.Options),
		// A bot the person just made answers unless they asked for a quiet one.
		Enabled: params.Enabled == nil || *params.Enabled,
	}
	for field, value := range map[string]string{
		"description":   bot.Description,
		"avatar":        bot.Avatar,
		"domain":        bot.Domain,
		"system prompt": bot.SystemPrompt,
		"agent":         bot.Agent,
		"account":       bot.Account,
	} {
		if err := checkBotText(field, value); err != nil {
			return client.BotInfo{}, err
		}
	}
	if err := checkBotOptions(bot.Options); err != nil {
		return client.BotInfo{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		minted, err := s.mintLocked()
		if err != nil {
			return client.BotInfo{}, err
		}
		id = minted
	} else if s.indexLocked(id) >= 0 {
		return client.BotInfo{}, fmt.Errorf("%w: %s", errBotExists, id)
	}
	now := s.now().UTC()
	bot.ID, bot.CreatedAt, bot.UpdatedAt = id, now, now
	previous := s.state.Bots
	s.state.Bots = append(append([]client.BotInfo{}, previous...), bot)
	if err := s.persistLocked(); err != nil {
		s.state.Bots = previous
		return client.BotInfo{}, err
	}
	return copyBot(bot), nil
}

// Update changes one bot and returns it as it was stored. A nil field leaves
// what was stored untouched and a pointer to the empty string clears it, which
// is what bot.update promises; a name that is cleared is refused, because a bot
// without a name is not one the person could find again.
func (s *botStore) Update(params client.BotUpdateParams) (client.BotInfo, error) {
	id := params.ID
	if !validBotID(id) {
		return client.BotInfo{}, fmt.Errorf("%w: %q", errInvalidBotID, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return client.BotInfo{}, fmt.Errorf("%w: %s", errBotNotFound, id)
	}
	previous := s.state.Bots[index]
	next := copyBot(previous)
	if params.Name != nil {
		name, err := botName(*params.Name)
		if err != nil {
			return client.BotInfo{}, err
		}
		next.Name = name
	}
	for _, text := range []struct {
		field  string
		value  *string
		target *string
		trim   bool
	}{
		{"description", params.Description, &next.Description, true},
		{"avatar", params.Avatar, &next.Avatar, true},
		{"domain", params.Domain, &next.Domain, true},
		{"system prompt", params.SystemPrompt, &next.SystemPrompt, false},
		{"agent", params.Agent, &next.Agent, true},
		{"account", params.Account, &next.Account, true},
	} {
		if text.value == nil {
			continue
		}
		value := *text.value
		if text.trim {
			value = strings.TrimSpace(value)
		}
		if err := checkBotText(text.field, value); err != nil {
			return client.BotInfo{}, err
		}
		*text.target = value
	}
	// A nil map leaves the picked options alone and an empty one clears them,
	// which is how bot.update reads the field it sends.
	if params.Options != nil {
		if err := checkBotOptions(params.Options); err != nil {
			return client.BotInfo{}, err
		}
		next.Options = cloneBotOptions(params.Options)
	}
	if params.Enabled != nil {
		next.Enabled = *params.Enabled
	}
	next.UpdatedAt = s.now().UTC()
	s.state.Bots[index] = next
	if err := s.persistLocked(); err != nil {
		s.state.Bots[index] = previous
		return client.BotInfo{}, err
	}
	return copyBot(next), nil
}

// Delete removes one bot and the folder it worked in, workspace included. The
// bot leaves bots.json first: a folder that could not be cleaned is reported
// with the bot that was removed, which is gone either way.
func (s *botStore) Delete(id string) (client.BotInfo, error) {
	if !validBotID(id) {
		return client.BotInfo{}, fmt.Errorf("%w: %q", errInvalidBotID, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return client.BotInfo{}, fmt.Errorf("%w: %s", errBotNotFound, id)
	}
	previous := s.state.Bots
	next := make([]client.BotInfo, 0, len(previous)-1)
	next = append(next, previous[:index]...)
	next = append(next, previous[index+1:]...)
	removed := previous[index]
	s.state.Bots = next
	if err := s.persistLocked(); err != nil {
		s.state.Bots = previous
		return client.BotInfo{}, err
	}
	if err := s.removeBotDirLocked(id); err != nil {
		return copyBot(removed), err
	}
	return copyBot(removed), nil
}

// EnsureWorkspace makes the folder one bot works in and returns it. A bot that
// left the list never gets its folder back: a removal is not undone by a late
// call of something that outlived it.
func (s *botStore) EnsureWorkspace(id string) (string, error) {
	dir, err := s.botDir(id)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.indexLocked(id) < 0 {
		return "", fmt.Errorf("%w: %s", errBotNotFound, id)
	}
	if err := os.MkdirAll(s.root, botDirMode); err != nil {
		return "", fmt.Errorf("honeycombd: create the bot folder of the data directory: %w", err)
	}
	if err := checkBotFolder(s.root, "the bot folder of the data directory"); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, botDirMode); err != nil {
		return "", fmt.Errorf("honeycombd: create the folder of the bot %q: %w", id, err)
	}
	// A link in the place of the folder would lead the workspace, and everything
	// a session writes in it, outside the data directory.
	if err := checkBotFolder(dir, "the folder of the bot"); err != nil {
		return "", err
	}
	// An existing folder keeps the mode it was made with, so ask for the
	// intended one instead of trusting it.
	_ = os.Chmod(dir, botDirMode)
	workspace := filepath.Join(dir, botWorkspaceDirName)
	if err := os.MkdirAll(workspace, botDirMode); err != nil {
		return "", fmt.Errorf("honeycombd: create the workspace of the bot %q: %w", id, err)
	}
	if err := checkBotFolder(workspace, "the workspace of the bot"); err != nil {
		return "", err
	}
	_ = os.Chmod(workspace, botDirMode)
	return workspace, nil
}

// RemoveBotDir removes the folder of one bot, workspace included. It is the only
// place that removes one, and it is called when the bot itself is deleted: the
// folder of a bot that is still stored is never touched.
func (s *botStore) RemoveBotDir(id string) error {
	if _, err := s.botDir(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removeBotDirLocked(id)
}

// removeBotDirLocked removes the folder of one bot; the caller holds the lock.
func (s *botStore) removeBotDirLocked(id string) error {
	dir, err := s.botDir(id)
	if err != nil {
		return err
	}
	// The folder that holds the bots is checked first: a link in its place would
	// make the removal below delete a folder this daemon never made.
	info, err := os.Lstat(s.root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("honeycombd: look at the bot folder of the data directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("honeycombd: the bot folder of the data directory is not a folder this daemon made; remove it by hand")
	}
	if info, err := os.Lstat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("honeycombd: look at the folder of the bot %q: %w", id, err)
	} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("honeycombd: the folder of the bot %q is not a folder this daemon made; remove it by hand", id)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("honeycombd: remove the folder of the bot %q: %w", id, err)
	}
	return nil
}

// botDir returns the folder of one bot and proves it is a folder strictly below
// the bots folder of the data directory: the identifier is checked and the
// result is compared with the folder it has to sit in, so no identifier can name
// anything else.
func (s *botStore) botDir(id string) (string, error) {
	if !validBotID(id) {
		return "", fmt.Errorf("%w: %q", errInvalidBotID, id)
	}
	dir := filepath.Join(s.root, id)
	rel, err := filepath.Rel(s.root, dir)
	if err != nil || rel != id || rel == "." || rel == ".." || strings.ContainsAny(rel, "/\\") {
		return "", fmt.Errorf("%w: %q", errInvalidBotID, id)
	}
	return dir, nil
}

// checkBotFolder refuses a folder of the store that is a link or a file: the
// store makes its folders, gives them their mode and deletes them below the data
// directory, and none of that may happen somewhere else. The data directory
// itself may be reached through a link.
func checkBotFolder(dir, what string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("honeycombd: %s is not a folder this daemon made; remove it by hand", what)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("honeycombd: %s is not a folder this daemon made; remove it by hand", what)
	}
	return nil
}

// mintLocked mints an identifier no bot carries yet; the caller holds the lock.
func (s *botStore) mintLocked() (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		id, err := newBotID()
		if err != nil {
			return "", err
		}
		if s.indexLocked(id) < 0 {
			return id, nil
		}
	}
	return "", errors.New("honeycombd: no free bot id could be minted")
}

// indexLocked finds one bot; the caller holds the lock.
func (s *botStore) indexLocked(id string) int {
	for i := range s.state.Bots {
		if s.state.Bots[i].ID == id {
			return i
		}
	}
	return -1
}

// persistLocked writes bots.json atomically; the caller holds the lock. The
// temporary file is a sibling of the list, so the rename that puts it in place
// stays inside one file system and is a single step for a reader.
func (s *botStore) persistLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, botDirMode); err != nil {
		return fmt.Errorf("honeycombd: create the bot directory: %w", err)
	}
	// A list with no bot in it is written as an empty list, never as null: what
	// openBots reads back holds a list of bots or it is damaged.
	state := s.state
	if state.Bots == nil {
		state.Bots = []client.BotInfo{}
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("honeycombd: encode bots: %w", err)
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, botsFileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("honeycombd: write bots: %w", err)
	}
	name := tmp.Name()
	discard := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if _, err := tmp.Write(raw); err != nil {
		discard()
		return fmt.Errorf("honeycombd: write bots: %w", err)
	}
	// The whole list reaches the disk before the rename puts it in place, so a
	// daemon that dies at any point leaves either the previous list or this one.
	if err := tmp.Sync(); err != nil {
		discard()
		return fmt.Errorf("honeycombd: sync bots: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("honeycombd: close bots: %w", err)
	}
	_ = os.Chmod(name, botFileMode)
	if err := os.Rename(name, s.path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("honeycombd: replace bots: %w", err)
	}
	return nil
}

// botName checks the readable name of a bot. A bot without one is refused: the
// daemon ships no bot that a nameless one could fall back to.
func botName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("honeycombd: a bot name is required")
	}
	if !utf8.ValidString(name) {
		return "", errors.New("honeycombd: the name of a bot is not valid UTF-8")
	}
	if len(name) > maxBotNameBytes {
		return "", fmt.Errorf("honeycombd: the name of a bot is longer than %d bytes", maxBotNameBytes)
	}
	return name, nil
}

// checkBotText keeps one stored text of a bot inside what the store accepts.
func checkBotText(field, value string) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("honeycombd: the %s of a bot is not valid UTF-8", field)
	}
	if len(value) > maxBotTextBytes {
		return fmt.Errorf("honeycombd: the %s of a bot is longer than %d bytes", field, maxBotTextBytes)
	}
	return nil
}

// checkBotOptions keeps the picked options of a bot inside what the store
// accepts: every key and value is one stored text, and a bot picks at most
// maxBotOptionCount of them. Without it a single call could write a map the
// size of a prompt into bots.json beside a system prompt the store refuses at
// the same length.
func checkBotOptions(options map[string]string) error {
	if len(options) > maxBotOptionCount {
		return fmt.Errorf("%w: the options of a bot have more than %d items", errBotInvalid, maxBotOptionCount)
	}
	for key, value := range options {
		if err := checkBotText("option key", key); err != nil {
			return fmt.Errorf("%w: %v", errBotInvalid, err)
		}
		if err := checkBotText("option value", value); err != nil {
			return fmt.Errorf("%w: %v", errBotInvalid, err)
		}
	}
	return nil
}

// cloneBotOptions copies the picked options of an agent, so a caller that keeps
// the map it sent cannot change what the store holds.
func cloneBotOptions(options map[string]string) map[string]string {
	if options == nil {
		return nil
	}
	out := make(map[string]string, len(options))
	for key, value := range options {
		out[key] = value
	}
	return out
}

// copyBot returns a bot a caller may keep or change without touching what the
// store holds.
func copyBot(bot client.BotInfo) client.BotInfo {
	bot.Options = cloneBotOptions(bot.Options)
	if bot.Adapters != nil {
		bot.Adapters = append([]string(nil), bot.Adapters...)
	}
	return bot
}

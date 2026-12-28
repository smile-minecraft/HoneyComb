package skillplacement

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// State layout. Receipts and journals are deliberately kept out of the account
// skill directories: an agent scanning its own skills must never pick up a
// bookkeeping file, and a receipt must survive a skill directory being cleared.
const (
	receiptsDirName = "receipts"
	journalsDirName = "journals"

	receiptVersion = 1
	journalVersion = 1

	// tempSuffix names the temporary file an atomic state write renames over
	// its target. A file carrying it is never read.
	tempSuffix = ".tmp-"
)

// DefaultStateDir is the placement state directory under a honeycomb data
// directory.
func DefaultStateDir(dataDir string) string {
	return filepath.Join(dataDir, "state", "skill-placement")
}

// Mechanism records how a skill reached an account.
type Mechanism string

const (
	// MechanismAlias means the account holds a link back to the canonical copy.
	MechanismAlias Mechanism = "alias"
	// MechanismCopy means the account holds a verified copy.
	MechanismCopy Mechanism = "copy"
)

// ReceiptEntry is one skill this engine placed into one account.
type ReceiptEntry struct {
	Name      string    `json:"name"`
	Mechanism Mechanism `json:"mechanism"`
	Digest    string    `json:"digest"`
	Target    string    `json:"target"`
	PlacedAt  time.Time `json:"placedAt"`
}

// Receipt is the record of everything one engine owns in one account. It is
// the only authority for what may be overwritten or removed.
type Receipt struct {
	Version    int            `json:"version"`
	AccountKey string         `json:"accountKey"`
	SourceDir  string         `json:"sourceDir"`
	TargetDir  string         `json:"targetDir"`
	UpdatedAt  time.Time      `json:"updatedAt"`
	Entries    []ReceiptEntry `json:"entries"`
}

// Journal is written before a sync changes anything and removed after the
// receipt is updated. A journal found at startup is the fingerprint of a crash.
type Journal struct {
	Version    int       `json:"version"`
	AccountKey string    `json:"accountKey"`
	TargetDir  string    `json:"targetDir"`
	StartedAt  time.Time `json:"startedAt"`
	Desired    []string  `json:"desired"`
}

// ReceiptPath is where the receipt for an account lives.
func ReceiptPath(stateDir, accountKey string) string {
	return filepath.Join(stateDir, receiptsDirName, AccountKey(accountKey)+".json")
}

// JournalPath is where the journal for an account lives.
func JournalPath(stateDir, accountKey string) string {
	return filepath.Join(stateDir, journalsDirName, AccountKey(accountKey)+".json")
}

// AccountKey turns an arbitrary account identifier into a file name that is
// safe on every supported platform. An identifier that is already safe is used
// verbatim; anything else is sanitised and suffixed with a short hash so two
// different accounts can never share one state file.
func AccountKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = "default"
	}
	var builder strings.Builder
	for _, r := range strings.ToLower(trimmed) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			builder.WriteRune(r)
		default:
			builder.WriteByte('-')
		}
	}
	safe := strings.Trim(builder.String(), "-.")
	if safe == "" {
		safe = "account"
	}
	if len(safe) > 64 {
		safe = safe[:64]
	}
	if safe == trimmed {
		return safe
	}
	sum := sha256.Sum256([]byte(trimmed))
	return safe + "-" + hex.EncodeToString(sum[:])[:12]
}

// readReceipt loads a receipt. A missing file is not an error.
func readReceipt(path string) (Receipt, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Receipt{}, false, nil
		}
		return Receipt{}, false, fmt.Errorf("skillplacement: read receipt: %w", err)
	}
	var receipt Receipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return Receipt{}, false, fmt.Errorf("skillplacement: decode receipt %s: %w", path, err)
	}
	return receipt, true, nil
}

// readJournal loads one journal file.
func readJournal(path string) (Journal, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Journal{}, fmt.Errorf("read journal: %w", err)
	}
	var journal Journal
	if err := json.Unmarshal(raw, &journal); err != nil {
		return Journal{}, fmt.Errorf("decode journal: %w", err)
	}
	return journal, nil
}

// writeJSONAtomic writes a state file by renaming a fully written temporary
// file over it, so a crash can never leave a half-written receipt or journal.
func writeJSONAtomic(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("skillplacement: encode %s: %w", filepath.Base(path), err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("skillplacement: create state directory: %w", err)
	}
	temp := path + tempSuffix + randomSuffix()
	file, err := os.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("skillplacement: create %s: %w", filepath.Base(temp), err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("skillplacement: write %s: %w", filepath.Base(path), err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return fmt.Errorf("skillplacement: sync %s: %w", filepath.Base(path), err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("skillplacement: close %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("skillplacement: publish %s: %w", filepath.Base(path), err)
	}
	return nil
}

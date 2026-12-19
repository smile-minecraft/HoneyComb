package bot

import (
	"fmt"
	"strings"
	"time"
)

// PRApprovalCard is the card a human merges or rejects a finished pull request
// from. It is the bot face of the pull request approval step: the bees finished
// the work and the reviewer passed it, and the merge waits for a human with a
// button.
type PRApprovalCard struct {
	// CardID identifies the card. It is the value the buttons carry.
	CardID string `json:"cardId"`
	// Domain routes the card to the domain channel the work belongs to.
	Domain Domain `json:"domain"`
	// ProjectID and WorkID name the work the pull request closes.
	ProjectID string `json:"projectId,omitempty"`
	WorkID    string `json:"workId,omitempty"`
	// Title is the headline of the card.
	Title string `json:"title"`
	// Summary is the human readable body: what changed and why.
	Summary string `json:"summary,omitempty"`
	// PRURL is the pull request page, empty when none was opened yet.
	PRURL string `json:"prUrl,omitempty"`
	// BranchName is the head branch of the pull request.
	BranchName string `json:"branchName,omitempty"`
	// HeadSHA is the commit that was reviewed.
	HeadSHA string `json:"headSha,omitempty"`
	// FilesChanged, Additions and Deletions summarise the diff.
	FilesChanged int `json:"filesChanged,omitempty"`
	Additions    int `json:"additions,omitempty"`
	Deletions    int `json:"deletions,omitempty"`
	// Verification is the verification summary that passed before the card.
	Verification string `json:"verification,omitempty"`
	// BotName and Avatar sign the card.
	BotName string `json:"botName,omitempty"`
	Avatar  string `json:"avatar,omitempty"`
	// CreatedAt is the time the card was raised.
	CreatedAt time.Time `json:"createdAt"`
}

// Validate rejects a card that cannot be routed or answered.
func (c PRApprovalCard) Validate() error {
	if strings.TrimSpace(c.CardID) == "" {
		return fmt.Errorf("%w: card id is required", ErrInvalidCard)
	}
	if !c.Domain.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidDomain, c.Domain)
	}
	if strings.TrimSpace(c.Title) == "" {
		return fmt.Errorf("%w: title is required", ErrInvalidCard)
	}
	return nil
}

// Actions lists the buttons of the card in display order.
func (c PRApprovalCard) Actions() []Action { return ActionsOf(CardPRApproval) }

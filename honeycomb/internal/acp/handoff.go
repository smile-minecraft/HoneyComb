package acp

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrSessionResume reports that a session could not be rebuilt from a snapshot.
var ErrSessionResume = errors.New("acp: session resume failed")

// HandoffMessage is one transcript message carried into a rebuilt session.
type HandoffMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
	// Images is how many images were attached to the message. The images are
	// not repeated in a rebuilt session, so the brief only says they were there.
	Images int `json:"images,omitempty"`
	// Files names the attachments when the transcript recorded names, or when a
	// message carried a file that is not an image. Empty leaves the brief to
	// Images, which is how an older image-only transcript stays worded.
	Files []string `json:"files,omitempty"`
}

// SessionSnapshot is the portable state of an agent session. It is the input of
// both resume paths: providers that support session/load ignore everything but
// the identifiers, while providers that do not are handed the rendered summary
// produced by BuildHandoffPrompt.
type SessionSnapshot struct {
	// SessionID is the previous ACP session identifier.
	SessionID string `json:"sessionId,omitempty"`
	// ProviderID is the provider that owned the previous session.
	ProviderID string `json:"providerId,omitempty"`
	// Goal is the objective the session was working towards.
	Goal string `json:"goal,omitempty"`
	// ModifiedFiles lists the files the session already touched.
	ModifiedFiles []string `json:"modifiedFiles,omitempty"`
	// KeyFindings lists the facts the next session must not rediscover.
	KeyFindings []string `json:"keyFindings,omitempty"`
	// RemainingSteps lists the work still outstanding.
	RemainingSteps []string `json:"remainingSteps,omitempty"`
	// LastMessages are the tail messages of the previous transcript.
	LastMessages []HandoffMessage `json:"lastMessages,omitempty"`
}

// ResumeMode records how a follow-up session was reconstructed.
type ResumeMode string

const (
	// ResumeModeSessionLoad marks an in-place resume through session/load.
	ResumeModeSessionLoad ResumeMode = "session_load"
	// ResumeModeHandoff marks a fresh session seeded with a handoff prompt.
	ResumeModeHandoff ResumeMode = "handoff"
)

// ResumedSession reports the session produced by ResumeSession.
type ResumedSession struct {
	// SessionID is the session the caller continues to prompt.
	SessionID string `json:"sessionId"`
	// ProviderID is the provider that owns the session.
	ProviderID string `json:"providerId"`
	// Mode is the resume path that was taken.
	Mode ResumeMode `json:"mode"`
	// HandoffPrompt is the rendered summary sent on the handoff path.
	HandoffPrompt string `json:"handoffPrompt,omitempty"`
	// StopReason is the stop reason of the seed prompt on the handoff path.
	StopReason string `json:"stopReason,omitempty"`
}

// SessionHost is the subset of Client required to resume a session, so tests
// and alternative hosts can drive ResumeSession without a live process.
type SessionHost interface {
	Capabilities() ProviderCapabilities
	NewSession(ctx context.Context) (string, error)
	LoadSession(ctx context.Context, sessionID string) (string, error)
	Prompt(ctx context.Context, sessionID string, text string) (PromptResult, error)
}

// BuildHandoffPrompt renders snapshot as a deterministic structured summary. It
// uses no clock, no randomness, and no host specific data, so the same snapshot
// always yields byte-identical output.
func BuildHandoffPrompt(snapshot SessionSnapshot) string {
	var b strings.Builder
	b.WriteString("## Handoff Summary\n\n")
	b.WriteString("You are continuing work that started in another agent session.\n")
	if provider := strings.TrimSpace(snapshot.ProviderID); provider != "" {
		fmt.Fprintf(&b, "Previous provider: %s\n", provider)
	}
	if session := strings.TrimSpace(snapshot.SessionID); session != "" {
		fmt.Fprintf(&b, "Previous session: %s\n", session)
	}

	if goal := strings.TrimSpace(snapshot.Goal); goal != "" {
		b.WriteString("\n### Goal\n")
		b.WriteString(goal)
		b.WriteString("\n")
	}
	if files := trimmedList(snapshot.ModifiedFiles); len(files) > 0 {
		b.WriteString("\n### Modified files\n")
		for _, file := range files {
			fmt.Fprintf(&b, "- %s\n", file)
		}
	}
	if findings := trimmedList(snapshot.KeyFindings); len(findings) > 0 {
		b.WriteString("\n### Key findings\n")
		for _, finding := range findings {
			fmt.Fprintf(&b, "- %s\n", finding)
		}
	}
	if steps := trimmedList(snapshot.RemainingSteps); len(steps) > 0 {
		b.WriteString("\n### Remaining steps\n")
		for i, step := range steps {
			fmt.Fprintf(&b, "%d. %s\n", i+1, step)
		}
	}
	if messages := trimmedMessages(snapshot.LastMessages); len(messages) > 0 {
		b.WriteString("\n### Recent messages\n")
		for _, message := range messages {
			role := strings.TrimSpace(message.Role)
			if role == "" {
				role = "message"
			}
			fmt.Fprintf(&b, "- %s: %s\n", role, handoffText(message))
		}
	}

	b.WriteString("\nContinue from the remaining steps above without repeating completed work.\n")
	return b.String()
}

// trimmedList returns the non-blank entries of values with surrounding space
// removed.
func trimmedList(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// handoffText renders one message of the brief: its text, and the attachments
// it carried. A message that was attachments alone keeps a line of its own
// instead of vanishing from the brief.
func handoffText(message HandoffMessage) string {
	text := collapseWhitespace(message.Text)
	note := attachmentNote(message)
	switch {
	case note == "":
		return text
	case text == "":
		return "(" + note + ")"
	default:
		return text + " (" + note + ")"
	}
}

// attachmentNote says which files a message carried. Named files are listed.
// A message that only counted unnamed images keeps the older image note.
func attachmentNote(message HandoffMessage) string {
	if len(message.Files) == 0 {
		return imageNote(message.Images)
	}
	noun := "attachment"
	if len(message.Files) != 1 {
		noun = "attachments"
	}
	return fmt.Sprintf("%d %s: %s", len(message.Files), noun, strings.Join(message.Files, ", "))
}

// imageNote says how many images a message carried, for a brief that repeats
// no images.
func imageNote(count int) string {
	switch {
	case count <= 0:
		return ""
	case count == 1:
		return "1 image attached"
	default:
		return fmt.Sprintf("%d images attached", count)
	}
}

// trimmedMessages returns the messages that carry text or attachments.
func trimmedMessages(messages []HandoffMessage) []HandoffMessage {
	out := make([]HandoffMessage, 0, len(messages))
	for _, message := range messages {
		if strings.TrimSpace(message.Text) != "" || message.Images > 0 || len(message.Files) > 0 {
			out = append(out, message)
		}
	}
	return out
}

// collapseWhitespace folds every run of whitespace into a single space so a
// multi-line message stays on one bullet line.
func collapseWhitespace(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// ResumeSession rebuilds snapshot on host. When the provider declares
// SupportsSessionLoad it is resumed in place with session/load; otherwise the
// host opens a fresh session and seeds it with BuildHandoffPrompt, because ACP
// session/new carries no free-form context field.
func ResumeSession(ctx context.Context, host SessionHost, snapshot SessionSnapshot) (ResumedSession, error) {
	if host == nil {
		return ResumedSession{}, fmt.Errorf("%w: session host is required", ErrSessionResume)
	}
	caps := host.Capabilities()
	if caps.SupportsSessionLoad {
		if strings.TrimSpace(snapshot.SessionID) == "" {
			return ResumedSession{}, fmt.Errorf("%w: provider %q requires a session id for session/load", ErrSessionResume, caps.ID)
		}
		sessionID, err := host.LoadSession(ctx, snapshot.SessionID)
		if err != nil {
			return ResumedSession{}, fmt.Errorf("%w: session/load: %w", ErrSessionResume, err)
		}
		return ResumedSession{
			SessionID:  sessionID,
			ProviderID: caps.ID,
			Mode:       ResumeModeSessionLoad,
		}, nil
	}

	prompt := BuildHandoffPrompt(snapshot)
	sessionID, err := host.NewSession(ctx)
	if err != nil {
		return ResumedSession{}, fmt.Errorf("%w: session/new: %w", ErrSessionResume, err)
	}
	result, err := host.Prompt(ctx, sessionID, prompt)
	if err != nil {
		return ResumedSession{}, fmt.Errorf("%w: seeding handoff prompt: %w", ErrSessionResume, err)
	}
	return ResumedSession{
		SessionID:     sessionID,
		ProviderID:    caps.ID,
		Mode:          ResumeModeHandoff,
		HandoffPrompt: prompt,
		StopReason:    result.StopReason,
	}, nil
}

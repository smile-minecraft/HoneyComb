package acp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
)

// pngBytes is a 1x1 PNG, the smallest image a prompt can carry.
func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewNRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("build a PNG: %v", err)
	}
	return buffer.Bytes()
}

// promptBlocks decodes the prompt array of one session/prompt as it reached the
// agent.
func promptBlocks(t *testing.T, params json.RawMessage) []map[string]string {
	t.Helper()
	var sent struct {
		Prompt []map[string]string `json:"prompt"`
	}
	if err := json.Unmarshal(params, &sent); err != nil {
		t.Fatalf("decode the prompt params: %v", err)
	}
	return sent.Prompt
}

// TestPromptSendsAnImageBlock pins the wire shape of an image prompt: a text
// block for the message, and one image block per image with the type the
// caller detected and the base64 of its bytes.
func TestPromptSendsAnImageBlock(t *testing.T) {
	agent := newScriptedAgent(func(*scriptedAgent, string, int) (promptOutcome, error) {
		return promptOutcome{stopReason: "end_turn"}, nil
	})
	agent.images = true
	client := newClientWithAgent(t, mockCapabilities("images", true, false), agent.serve)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if !client.ImagesInPrompt() {
		t.Fatal("ImagesInPrompt() = false, want what the handshake declared")
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	image := pngBytes(t)
	if _, err := client.PromptWithImages(ctx, sessionID, "look at this", []PromptImage{{MIMEType: "image/png", Data: image}}); err != nil {
		t.Fatalf("PromptWithImages() error: %v", err)
	}
	params := agent.promptParams()
	if len(params) != 1 {
		t.Fatalf("the agent received %d prompts, want 1", len(params))
	}
	blocks := promptBlocks(t, params[0])
	if len(blocks) != 2 {
		t.Fatalf("prompt = %v, want a text block and an image block", blocks)
	}
	if blocks[0]["type"] != BlockTypeText || blocks[0]["text"] != "look at this" {
		t.Fatalf("first block = %v, want the text of the message", blocks[0])
	}
	if blocks[1]["type"] != BlockTypeImage || blocks[1]["mimeType"] != "image/png" {
		t.Fatalf("second block = %v, want an image block", blocks[1])
	}
	if blocks[1]["data"] != base64.StdEncoding.EncodeToString(image) {
		t.Fatal("the image block carries different bytes than the ones the caller handed over")
	}
}

// TestPromptOfImagesAloneCarriesNoTextBlock pins that a message of images alone
// reaches the agent as image blocks, which is how a pasted screenshot without a
// word travels.
func TestPromptOfImagesAloneCarriesNoTextBlock(t *testing.T) {
	agent := newScriptedAgent(func(*scriptedAgent, string, int) (promptOutcome, error) {
		return promptOutcome{stopReason: "end_turn"}, nil
	})
	agent.images = true
	client := newClientWithAgent(t, mockCapabilities("images-alone", true, false), agent.serve)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	image := pngBytes(t)
	if _, err := client.PromptWithImages(ctx, sessionID, "  ", []PromptImage{{MIMEType: "image/png", Data: image}}); err != nil {
		t.Fatalf("PromptWithImages() error: %v", err)
	}
	params := agent.promptParams()
	if len(params) != 1 {
		t.Fatalf("the agent received %d prompts, want 1", len(params))
	}
	blocks := promptBlocks(t, params[0])
	if len(blocks) != 1 || blocks[0]["type"] != BlockTypeImage {
		t.Fatalf("prompt = %v, want one image block", blocks)
	}
}

// TestPromptRefusesImagesWhenTheAgentTakesNone pins that an image never leaves
// the host for an agent that declared no image support.
func TestPromptRefusesImagesWhenTheAgentTakesNone(t *testing.T) {
	agent := newScriptedAgent(func(*scriptedAgent, string, int) (promptOutcome, error) {
		return promptOutcome{stopReason: "end_turn"}, nil
	})
	client := newClientWithAgent(t, mockCapabilities("no-images", true, false), agent.serve)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if client.ImagesInPrompt() {
		t.Fatal("ImagesInPrompt() = true, want false for an agent that declares no image support")
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	_, err = client.PromptWithImages(ctx, sessionID, "look", []PromptImage{{MIMEType: "image/png", Data: pngBytes(t)}})
	if !errors.Is(err, ErrImagesUnsupported) {
		t.Fatalf("PromptWithImages() error = %v, want ErrImagesUnsupported", err)
	}
	if params := agent.promptParams(); len(params) != 0 {
		t.Fatalf("the agent received %d prompts, want none", len(params))
	}
	if _, err := client.Prompt(ctx, sessionID, "just words"); err != nil {
		t.Fatalf("Prompt() error = %v, want a text prompt to go through", err)
	}
}

// TestPromptRefusesAnImageBlockWithoutData pins the protocol check: a block
// that names an image and carries no bytes is refused before it is sent.
func TestPromptRefusesAnImageBlockWithoutData(t *testing.T) {
	agent := newScriptedAgent(func(*scriptedAgent, string, int) (promptOutcome, error) {
		return promptOutcome{stopReason: "end_turn"}, nil
	})
	agent.images = true
	client := newClientWithAgent(t, mockCapabilities("broken-image", true, false), agent.serve)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	_, err = client.PromptContent(ctx, sessionID, []ContentBlock{{Type: BlockTypeImage, MIMEType: "image/png"}})
	if !errors.Is(err, ErrProtocol) {
		t.Fatalf("PromptContent() error = %v, want ErrProtocol", err)
	}
}

// TestBuildHandoffNotesTheImagesOfAMessage pins the brief of a rebuilt
// conversation: the images of an earlier message are not repeated, and the
// brief says that the message carried them. A message of images alone keeps a
// line of its own instead of vanishing.
func TestBuildHandoffNotesTheImagesOfAMessage(t *testing.T) {
	plain := BuildHandoffPrompt(SessionSnapshot{
		Goal:         "Ship it",
		LastMessages: []HandoffMessage{{Role: "user", Text: "run the tests"}},
	})
	if plain != BuildHandoffPrompt(SessionSnapshot{
		Goal:         "Ship it",
		LastMessages: []HandoffMessage{{Role: "user", Text: "run the tests"}},
	}) {
		t.Fatal("BuildHandoffPrompt is not deterministic")
	}
	if strings.Contains(plain, "image") {
		t.Fatalf("a brief of text alone mentions an image:\n%s", plain)
	}

	brief := BuildHandoffPrompt(SessionSnapshot{
		Goal: "Ship it",
		LastMessages: []HandoffMessage{
			{Role: "user", Text: "look at this", Images: 1},
			{Role: "user", Images: 2},
		},
	})
	if !strings.Contains(brief, "- user: look at this (1 image attached)") {
		t.Fatalf("the brief does not note the image of the message:\n%s", brief)
	}
	if !strings.Contains(brief, "- user: (2 images attached)") {
		t.Fatalf("a message of images alone vanished from the brief:\n%s", brief)
	}
}

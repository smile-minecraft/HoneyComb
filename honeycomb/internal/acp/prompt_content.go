package acp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// The block types of a session/prompt payload.
const (
	BlockTypeText  = "text"
	BlockTypeImage = "image"
)

// ErrImagesUnsupported reports an agent that declares no image support in its
// prompt capabilities, so an image block would be dropped on its side instead
// of reaching the model.
var ErrImagesUnsupported = errors.New("the agent does not accept images in a prompt")

// ContentBlock is one block of a session/prompt payload. A text block carries
// Text; an image block carries MIMEType and the base64 of its bytes in Data.
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

// PromptImage is one image of a prompt: the type the daemon detected in the
// bytes, and the bytes themselves.
type PromptImage struct {
	MIMEType string
	Data     []byte
}

// PromptWithImages sends a prompt of text and images and waits for the agent
// to finish the turn. Empty text is allowed when there is at least one image,
// which is how a message of images alone reaches the agent.
func (c *Client) PromptWithImages(ctx context.Context, sessionID string, text string, images []PromptImage) (PromptResult, error) {
	blocks := make([]ContentBlock, 0, len(images)+1)
	if strings.TrimSpace(text) != "" {
		blocks = append(blocks, ContentBlock{Type: BlockTypeText, Text: text})
	}
	for _, image := range images {
		blocks = append(blocks, ContentBlock{
			Type:     BlockTypeImage,
			MIMEType: image.MIMEType,
			Data:     base64.StdEncoding.EncodeToString(image.Data),
		})
	}
	return c.PromptContent(ctx, sessionID, blocks)
}

// PromptContent sends a prompt built from content blocks and waits for the
// agent to finish the turn. An image block is refused before anything leaves
// the host when the agent declared no image support, so the caller learns about
// the missing capability instead of the model silently seeing no image.
func (c *Client) PromptContent(ctx context.Context, sessionID string, blocks []ContentBlock) (PromptResult, error) {
	if err := c.requireInitialized(); err != nil {
		return PromptResult{}, err
	}
	trimmedSession := strings.TrimSpace(sessionID)
	if trimmedSession == "" {
		return PromptResult{}, fmt.Errorf("%w: session id is required for session/prompt", ErrProtocol)
	}
	if len(blocks) == 0 {
		return PromptResult{}, fmt.Errorf("%w: prompt blocks are required for session/prompt", ErrProtocol)
	}
	images := 0
	for _, block := range blocks {
		if block.Type != BlockTypeImage {
			continue
		}
		images++
		if block.MIMEType == "" || block.Data == "" {
			return PromptResult{}, fmt.Errorf("%w: an image block needs a mime type and its base64 data", ErrProtocol)
		}
	}
	if images > 0 && !c.imagesInPrompt() {
		return PromptResult{}, ErrImagesUnsupported
	}
	turn, err := c.beginTurn(trimmedSession)
	if err != nil {
		return PromptResult{}, err
	}
	defer func() {
		c.endTurn(trimmedSession)
		// An agent that was told to stop may have gone on until just now.
		c.closeStreams(trimmedSession)
	}()

	params := map[string]any{
		"sessionId": trimmedSession,
		"prompt":    blocks,
	}
	var result PromptResult
	result.TurnID = turn.id
	callErr := c.call(ctx, "session/prompt", params, &result)
	status := turnStatus(result.StopReason, callErr)
	if errors.Is(callErr, context.Canceled) || errors.Is(callErr, context.DeadlineExceeded) {
		// An abandoned turn leaves the agent running, so ask it to stop and
		// release any permission request that is still waiting for a human.
		_ = c.notifyCancel(trimmedSession, turn)
		c.cancelSessionPermissions(trimmedSession)
	}
	c.finishStream()
	c.finishTurn(trimmedSession, turn, status)
	if callErr != nil {
		return PromptResult{TurnID: turn.id}, callErr
	}
	return result, nil
}

// ImagesInPrompt reports whether the agent of this connection declared that it
// takes images in a prompt. It is false until the handshake ran.
func (c *Client) ImagesInPrompt() bool { return c.imagesInPrompt() }

// imagesInPrompt reads the image capability of the handshake.
func (c *Client) imagesInPrompt() bool {
	handshake, initialized := c.Handshake()
	return initialized && handshake.AgentCapabilities.PromptCapabilities.Image
}

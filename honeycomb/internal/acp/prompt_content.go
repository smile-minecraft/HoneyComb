package acp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// The block types of a session/prompt payload.
const (
	BlockTypeText     = "text"
	BlockTypeImage    = "image"
	BlockTypeResource = "resource"
)

// Attachment kinds the prompt builder understands. They match the kinds the
// daemon stores.
const (
	AttachmentKindImage  = "image"
	AttachmentKindText   = "text"
	AttachmentKindBinary = "binary"
)

// ErrImagesUnsupported reports an agent that declares no image support in its
// prompt capabilities, so an image block would be dropped on its side instead
// of reaching the model.
var ErrImagesUnsupported = errors.New("the agent does not accept images in a prompt")

// ErrEmbeddedContextUnsupported reports an agent that declares no embedded
// context support, so a resource block would be dropped on its side.
var ErrEmbeddedContextUnsupported = errors.New("the agent does not accept embedded context in a prompt")

// ContentBlock is one block of a session/prompt payload. A text block carries
// Text; an image block carries MIMEType and the base64 of its bytes in Data;
// a resource block carries Resource.
type ContentBlock struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	MIMEType string            `json:"mimeType,omitempty"`
	Data     string            `json:"data,omitempty"`
	Resource *EmbeddedResource `json:"resource,omitempty"`
}

// EmbeddedResource is the ACP resource object embedded in a prompt when the
// agent accepts embedded context. Text and Blob are mutually exclusive.
type EmbeddedResource struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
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
	images, resources := 0, 0
	for _, block := range blocks {
		switch block.Type {
		case BlockTypeImage:
			images++
			if block.MIMEType == "" || block.Data == "" {
				return PromptResult{}, fmt.Errorf("%w: an image block needs a mime type and its base64 data", ErrProtocol)
			}
		case BlockTypeResource:
			resources++
			if block.Resource == nil || block.Resource.URI == "" || (block.Resource.Text == "" && block.Resource.Blob == "") {
				return PromptResult{}, fmt.Errorf("%w: a resource block needs a uri and text or a blob", ErrProtocol)
			}
		}
	}
	if images > 0 && !c.imagesInPrompt() {
		return PromptResult{}, ErrImagesUnsupported
	}
	if resources > 0 && !c.embeddedContextInPrompt() {
		return PromptResult{}, ErrEmbeddedContextUnsupported
	}
	turn, err := c.beginTurn(trimmedSession)
	if err != nil {
		return PromptResult{}, err
	}
	defer func() {
		c.endTurn(trimmedSession)
		// An agent that was told to stop may have gone on until just now.
		c.finishStream()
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

// embeddedContextInPrompt reads the embedded-context capability of the handshake.
func (c *Client) embeddedContextInPrompt() bool {
	handshake, initialized := c.Handshake()
	return initialized && handshake.AgentCapabilities.PromptCapabilities.EmbeddedContext
}

// PromptAttachment is one file of a prompt. Kind selects the block. Path is the
// daemon-owned file of a binary attachment, never a path the caller sent.
type PromptAttachment struct {
	Name     string
	MIMEType string
	Kind     string
	Data     []byte
	Path     string
}

// KindOfMIME maps a detected MIME type to an attachment kind. It matches the
// daemon's classification for the types a message may carry.
func KindOfMIME(mime string) string {
	mime = strings.ToLower(strings.TrimSpace(mime))
	switch {
	case strings.HasPrefix(mime, "image/"):
		return AttachmentKindImage
	case mime == "application/pdf", mime == "application/zip", mime == "application/gzip",
		strings.HasPrefix(mime, "application/vnd.openxmlformats-officedocument."):
		return AttachmentKindBinary
	default:
		return AttachmentKindText
	}
}

// PromptWithAttachments sends a prompt of text and files and waits for the
// agent to finish the turn. Images go out as image blocks. UTF-8 text goes out
// as a resource block when the agent accepts embedded context, and otherwise as
// a text block that names the file. A binary document goes out as a resource
// blob when embedded context is accepted, and otherwise as a text block that
// names the daemon-owned path and the file's metadata.
func (c *Client) PromptWithAttachments(ctx context.Context, sessionID, text string, files []PromptAttachment) (PromptResult, error) {
	blocks := make([]ContentBlock, 0, len(files)+1)
	if strings.TrimSpace(text) != "" {
		blocks = append(blocks, ContentBlock{Type: BlockTypeText, Text: text})
	}
	embed := c.embeddedContextInPrompt()
	for _, file := range files {
		block, err := file.contentBlock(embed)
		if err != nil {
			return PromptResult{}, err
		}
		blocks = append(blocks, block)
	}
	return c.PromptContent(ctx, sessionID, blocks)
}

func (file PromptAttachment) contentBlock(embed bool) (ContentBlock, error) {
	kind := file.Kind
	if kind == "" {
		kind = KindOfMIME(file.MIMEType)
	}
	switch kind {
	case AttachmentKindImage:
		if file.MIMEType == "" || len(file.Data) == 0 {
			return ContentBlock{}, fmt.Errorf("%w: an image block needs a type and data", ErrProtocol)
		}
		return ContentBlock{
			Type: BlockTypeImage, MIMEType: file.MIMEType,
			Data: base64.StdEncoding.EncodeToString(file.Data),
		}, nil
	case AttachmentKindBinary:
		return binaryBlock(file, embed)
	default:
		if !utf8.Valid(file.Data) {
			return binaryBlock(file, embed)
		}
		return textFileBlock(file, embed), nil
	}
}

func textFileBlock(file PromptAttachment, embed bool) ContentBlock {
	if embed {
		return ContentBlock{Type: BlockTypeResource, Resource: &EmbeddedResource{
			URI: resourceURI(file.Path, file.Name), MIMEType: file.MIMEType, Text: string(file.Data),
		}}
	}
	return ContentBlock{Type: BlockTypeText, Text: formatAttachmentText(file.Name, file.MIMEType, len(file.Data), "", string(file.Data))}
}

func binaryBlock(file PromptAttachment, embed bool) (ContentBlock, error) {
	if len(file.Data) == 0 && file.Path == "" {
		return ContentBlock{}, fmt.Errorf("%w: a binary attachment needs bytes or a path", ErrProtocol)
	}
	if embed {
		if len(file.Data) == 0 {
			return ContentBlock{}, fmt.Errorf("%w: an embedded binary attachment needs bytes", ErrProtocol)
		}
		return ContentBlock{Type: BlockTypeResource, Resource: &EmbeddedResource{
			URI: resourceURI(file.Path, file.Name), MIMEType: file.MIMEType,
			Blob: base64.StdEncoding.EncodeToString(file.Data),
		}}, nil
	}
	return ContentBlock{Type: BlockTypeText, Text: formatAttachmentText(file.Name, file.MIMEType, len(file.Data), file.Path, "")}, nil
}

// formatAttachmentText is the text block used when the agent cannot take a
// resource. The body is the file only for UTF-8 text; a binary file contributes
// its path and metadata and never its bytes.
func formatAttachmentText(name, mime string, size int, path, body string) string {
	if name == "" {
		name = "attachment"
	}
	if mime == "" {
		mime = "application/octet-stream"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[attachment name=%q mime=%q bytes=%d", name, mime, size)
	if path != "" {
		fmt.Fprintf(&b, " path=%q", path)
	}
	b.WriteByte(']')
	if body != "" {
		b.WriteByte('\n')
		b.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			b.WriteByte('\n')
		}
		b.WriteString("[/attachment]")
	}
	return b.String()
}

// resourceURI names a file the daemon stored. A missing path becomes an
// attachment URI of the file name, which is a label and not a filesystem path.
func resourceURI(path, name string) string {
	if path != "" {
		slash := filepath.ToSlash(path)
		if !strings.HasPrefix(slash, "/") {
			slash = "/" + slash
		}
		return (&url.URL{Scheme: "file", Path: slash}).String()
	}
	if name == "" {
		name = "attachment"
	}
	return "attachment://" + url.PathEscape(name)
}

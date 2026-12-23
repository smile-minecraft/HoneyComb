package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Limits of the images a message carries.
//
// The local RPC reads at most 1 MiB of request body (gateway RPC), so the
// images travel inside session.send as base64 and the limits are sized to fit
// there: base64 of maxAttachmentTotalBytes is 699,052 bytes, and with a message
// text of maxMessageBytes the request stays under 800 KiB. Anything larger
// would need a second transport, which the one step of session.send avoids.
const (
	// maxAttachmentBytes bounds one image.
	maxAttachmentBytes = 384 << 10
	// maxAttachmentsPerMessage bounds how many images one message carries.
	maxAttachmentsPerMessage = 4
	// maxAttachmentTotalBytes bounds the images of one message together.
	maxAttachmentTotalBytes = 512 << 10
	// maxAttachmentSide bounds the width and the height of an image.
	maxAttachmentSide = 8192
	// maxAttachmentPixels bounds width times height, so a small file can not
	// decode into an enormous bitmap.
	maxAttachmentPixels = 32 << 20
)

// Where the images of the transcripts live and how they are stored.
const (
	// attachmentDirName is the folder of the images inside the data directory.
	attachmentDirName = "attachments"
	// attachmentDirPerm and attachmentFilePerm keep the images readable by the
	// daemon user alone.
	attachmentDirPerm  = 0o700
	attachmentFilePerm = 0o600
	// attachmentIDBytes is how many bytes of the content hash name one image.
	attachmentIDBytes = 16
)

// The image formats the daemon accepts.
const (
	mimePNG  = "image/png"
	mimeJPEG = "image/jpeg"
	mimeGIF  = "image/gif"
	mimeWebP = "image/webp"
)

// errNoSuchAttachment reports an image id a session does not hold.
var errNoSuchAttachment = errors.New("the session holds no image of that name")

// stageAttachments validates the images of one send and stores them. It
// returns the references the transcript keeps and a cleanup that removes what
// this call added, for a send that fails after the images are stored.
//
// Nothing the caller wrote about an image is trusted: the bytes are the only
// input, the format is read from them, and no path is ever taken from the
// caller.
func (d *Daemon) stageAttachments(sessionID string, drafts []client.SessionAttachmentDraft) ([]client.SessionAttachment, func(), error) {
	nothing := func() {}
	if len(drafts) == 0 {
		return nil, nothing, nil
	}
	if len(drafts) > maxAttachmentsPerMessage {
		return nil, nothing, fmt.Errorf("a message carries at most %d images, and this one has %d", maxAttachmentsPerMessage, len(drafts))
	}
	total := 0
	refs := make([]client.SessionAttachment, 0, len(drafts))
	stored := make([][]byte, 0, len(drafts))
	for _, draft := range drafts {
		data, ref, err := decodeAttachment(draft)
		if err != nil {
			return nil, nothing, err
		}
		total += len(data)
		if total > maxAttachmentTotalBytes {
			return nil, nothing, fmt.Errorf("the images of a message take at most %s, and these take more", humanBytes(maxAttachmentTotalBytes))
		}
		refs = append(refs, ref)
		stored = append(stored, data)
	}
	added := make([]string, 0, len(refs))
	for i, ref := range refs {
		path, err := d.attachmentPath(ref.ID)
		if err != nil {
			return nil, nothing, err
		}
		created, err := writeAttachmentFile(path, stored[i])
		if err != nil {
			removeFiles(added)
			return nil, nothing, err
		}
		if created {
			added = append(added, path)
		}
	}
	return refs, func() { removeFiles(added) }, nil
}

// decodeAttachment reads one image of a send. It answers the bytes and the
// reference the transcript keeps.
func decodeAttachment(draft client.SessionAttachmentDraft) ([]byte, client.SessionAttachment, error) {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(draft.Data))
	if err != nil {
		return nil, client.SessionAttachment{}, errors.New("an image of this message is not valid base64")
	}
	if len(data) == 0 {
		return nil, client.SessionAttachment{}, errors.New("an image of this message is empty")
	}
	if len(data) > maxAttachmentBytes {
		return nil, client.SessionAttachment{}, fmt.Errorf("an image of this message is %s; one image may be at most %s", humanBytes(len(data)), humanBytes(maxAttachmentBytes))
	}
	mimeType, width, height, err := sniffImage(data)
	if err != nil {
		return nil, client.SessionAttachment{}, err
	}
	if width > maxAttachmentSide || height > maxAttachmentSide || width*height > maxAttachmentPixels {
		return nil, client.SessionAttachment{}, fmt.Errorf("an image of this message is %dx%d pixels; the limit is %d pixels a side and %d megapixels", width, height, maxAttachmentSide, maxAttachmentPixels>>20)
	}
	return data, client.SessionAttachment{
		ID: attachmentID(data), MIMEType: mimeType, Bytes: len(data), Width: width, Height: height,
	}, nil
}

// attachmentID names an image by its content, so the same image is stored once.
func attachmentID(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:attachmentIDBytes])
}

// sniffImage reads the format and the size of an image from its bytes. Only
// PNG, JPEG, GIF and WebP are accepted. The size is read from the header and
// never by decoding the whole image, so a file that claims to be enormous
// costs nothing to refuse.
func sniffImage(data []byte) (mimeType string, width, height int, err error) {
	config, format, configErr := image.DecodeConfig(bytes.NewReader(data))
	switch format {
	case "png":
		mimeType = mimePNG
	case "jpeg":
		mimeType = mimeJPEG
	case "gif":
		mimeType = mimeGIF
	}
	if mimeType != "" && configErr == nil {
		if config.Width <= 0 || config.Height <= 0 {
			return "", 0, 0, errors.New("an image of this message has no size")
		}
		return mimeType, config.Width, config.Height, nil
	}
	if width, height, ok := webpSize(data); ok {
		if width <= 0 || height <= 0 {
			return "", 0, 0, errors.New("an image of this message has no size")
		}
		return mimeWebP, width, height, nil
	}
	if mimeType != "" {
		// The format is one the daemon takes, but its header is broken.
		return "", 0, 0, errors.New("an image of this message is damaged")
	}
	return "", 0, 0, errors.New("only PNG, JPEG, GIF and WebP images are accepted")
}

// webpSize reads the canvas size of a WebP file from its header. The standard
// library has no WebP decoder, so the three chunk layouts are read here: a
// lossy frame, a lossless frame, and the extended canvas that a lossy or
// lossless frame may sit in. Every read is bounded by the length of data.
func webpSize(data []byte) (width, height int, ok bool) {
	if len(data) < 16 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	switch string(data[12:16]) {
	case "VP8X":
		// A canvas of 24 bit width and height, one less than stored.
		if len(data) < 30 {
			return 0, 0, false
		}
		return int(le24(data[24:27])) + 1, int(le24(data[27:30])) + 1, true
	case "VP8L":
		// A signature byte, then 14 bit width and height, one less than stored.
		if len(data) < 25 || data[20] != 0x2f {
			return 0, 0, false
		}
		bits := uint32(data[21]) | uint32(data[22])<<8 | uint32(data[23])<<16 | uint32(data[24])<<24
		return int(bits&0x3fff) + 1, int(bits>>14&0x3fff) + 1, true
	case "VP8 ":
		// A frame tag, the key frame start code, then 14 bit width and height.
		if len(data) < 30 || !bytes.Equal(data[23:26], []byte{0x9d, 0x01, 0x2a}) {
			return 0, 0, false
		}
		return int(data[26]) | int(data[27]&0x3f)<<8, int(data[28]) | int(data[29]&0x3f)<<8, true
	}
	return 0, 0, false
}

// le24 reads a little endian 24 bit value.
func le24(raw []byte) int {
	return int(raw[0]) | int(raw[1])<<8 | int(raw[2])<<16
}

// messageAttachments lists the images a stored message carries, in the shape
// the agent mailbox takes. The bytes stay in the store and are read when the
// turn of the message starts.
func messageAttachments(message client.SessionMessage) []orchestrator.SessionAttachment {
	if len(message.Attachments) == 0 {
		return nil
	}
	out := make([]orchestrator.SessionAttachment, 0, len(message.Attachments))
	for _, attachment := range message.Attachments {
		out = append(out, orchestrator.SessionAttachment{ID: attachment.ID, MIMEType: attachment.MIMEType})
	}
	return out
}

// attachmentDir is the folder of every stored image.
func (d *Daemon) attachmentDir() string {
	return filepath.Join(filepath.Dir(d.sessions.path), attachmentDirName)
}

// attachmentPath returns the file of one image. The id is checked to be an id
// this daemon makes, so it can not name anything outside the folder.
func (d *Daemon) attachmentPath(id string) (string, error) {
	if len(id) != 2*attachmentIDBytes || strings.Trim(id, "0123456789abcdef") != "" {
		return "", fmt.Errorf("%w: %q", errNoSuchAttachment, id)
	}
	return filepath.Join(d.attachmentDir(), id), nil
}

// writeAttachmentFile stores one image and reports whether it was new. The
// bytes go to a temporary file that is renamed into place, so a reader never
// sees half an image.
func writeAttachmentFile(path string, data []byte) (bool, error) {
	if _, err := os.Stat(path); err == nil {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), attachmentDirPerm); err != nil {
		return false, fmt.Errorf("honeycombd: create the attachment folder: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, attachmentFilePerm); err != nil {
		return false, fmt.Errorf("honeycombd: store an image: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("honeycombd: store an image: %w", err)
	}
	return true, nil
}

// removeFiles deletes what it can and reports nothing: it only cleans up after
// a failure that is reported already.
func removeFiles(paths []string) {
	for _, path := range paths {
		_ = os.Remove(path)
	}
}

// humanBytes renders a size the way the message of a limit says it.
func humanBytes(size int) string {
	if size >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	}
	if size >= 1<<10 {
		return fmt.Sprintf("%d KB", size>>10)
	}
	return fmt.Sprintf("%d bytes", size)
}

// attachmentOf returns the reference one session holds for an image id. The
// transcript is the list of what a session may read, so an id of another
// session, or one that was never stored, is not found.
func (d *Daemon) attachmentOf(sessionID, attachmentID string) (client.SessionAttachment, error) {
	messages, err := d.sessions.Messages(sessionID, 0)
	if err != nil {
		return client.SessionAttachment{}, err
	}
	for _, message := range messages {
		for _, attachment := range message.Attachments {
			if attachment.ID == attachmentID {
				return attachment, nil
			}
		}
	}
	return client.SessionAttachment{}, errNoSuchAttachment
}

// attachmentData reads one image a session holds.
func (d *Daemon) attachmentData(sessionID, attachmentID string) (client.SessionAttachment, []byte, error) {
	attachment, err := d.attachmentOf(sessionID, attachmentID)
	if err != nil {
		return client.SessionAttachment{}, nil, err
	}
	path, err := d.attachmentPath(attachment.ID)
	if err != nil {
		return client.SessionAttachment{}, nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return client.SessionAttachment{}, nil, fmt.Errorf("honeycombd: read an image of session %s: %w", sessionID, err)
	}
	return attachment, data, nil
}

// agentNameOf is the name the user knows the agent of a session as, or "the
// agent" when the daemon does not know one yet.
func (d *Daemon) agentNameOf(sessionID string) string {
	if d.agents != nil {
		if state, err := d.agents.State(sessionID); err == nil && strings.TrimSpace(state.AgentName) != "" {
			return state.AgentName
		}
	}
	return "the agent"
}

// Attachment implements agentsession.Store: it reads one image a session holds.
func (s agentStore) Attachment(id, attachmentID string) (agentsession.Attachment, error) {
	attachment, data, err := s.d.attachmentData(id, attachmentID)
	if err != nil {
		return agentsession.Attachment{}, err
	}
	return agentsession.Attachment{ID: attachment.ID, MIMEType: attachment.MIMEType, Data: data}, nil
}

// handleSessionAttachment answers session.attachment: the bytes of one image of
// one message of a session. It answers only ids that session holds, and it is
// registered on the local socket alone.
func (d *Daemon) handleSessionAttachment(_ context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID    string `json:"sessionId"`
		AttachmentID string `json:"attachmentId"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	sessionID, attachmentID := strings.TrimSpace(p.SessionID), strings.TrimSpace(p.AttachmentID)
	if sessionID == "" || attachmentID == "" {
		return nil, invalidParams("sessionId and attachmentId are required")
	}
	attachment, data, err := d.attachmentData(sessionID, attachmentID)
	switch {
	case errors.Is(err, errNoSuchAttachment):
		return nil, notFound("session %q holds no image %q", sessionID, attachmentID)
	case errors.Is(err, errSessionNotFound):
		return nil, notFound("session %q is not found", sessionID)
	case err != nil:
		return nil, internalError(err)
	}
	return client.SessionAttachmentData{
		SessionID:  sessionID,
		Attachment: attachment,
		Data:       base64.StdEncoding.EncodeToString(data),
	}, nil
}

// dropSessionAttachments removes the stored images of a session that was just
// deleted, except the ones another session still holds.
func (d *Daemon) dropSessionAttachments(ids []string) {
	for _, id := range ids {
		if d.attachmentHeldElsewhere(id) {
			continue
		}
		if path, err := d.attachmentPath(id); err == nil {
			_ = os.Remove(path)
		}
	}
}

// attachmentHeldElsewhere reports whether any stored session still holds id.
func (d *Daemon) attachmentHeldElsewhere(id string) bool {
	for _, session := range d.sessions.List("") {
		messages, err := d.sessions.Messages(session.ID, 0)
		if err != nil {
			// A transcript that can not be read is a reason to keep the file.
			return true
		}
		for _, message := range messages {
			for _, attachment := range message.Attachments {
				if attachment.ID == id {
					return true
				}
			}
		}
	}
	return false
}

// attachmentIDs lists the images the transcript of a session holds.
func (d *Daemon) attachmentIDs(sessionID string) []string {
	messages, err := d.sessions.Messages(sessionID, 0)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(messages))
	for _, message := range messages {
		for _, attachment := range message.Attachments {
			ids = append(ids, attachment.ID)
		}
	}
	return ids
}

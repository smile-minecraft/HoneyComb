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

// Limits of the files a message carries.
//
// The files travel inside session.send as base64. Base64 of a message at the
// total limit, plus the text, fits in localRPCBodyBytes with room for a send
// that goes a little over the total so the application, not the socket, is
// what refuses it. A paired device keeps the gateway default and can not post
// anything near it.
const (
	// maxAttachmentBytes bounds one file. Base64 of it stays inside
	// client.MaxResponseBytes, which is what session.attachment reads back.
	maxAttachmentBytes = 10 << 20
	// maxAttachmentsPerMessage bounds how many files one message carries.
	maxAttachmentsPerMessage = 8
	// maxAttachmentTotalBytes bounds the files of one message together.
	maxAttachmentTotalBytes = 20 << 20
	// maxAttachmentSide bounds the width and the height of an image.
	maxAttachmentSide = 8192
	// maxAttachmentPixels bounds width times height, so a small file can not
	// decode into an enormous bitmap.
	maxAttachmentPixels = 32 << 20
)

// localRPCBodyBytes is the JSON-RPC request body the server on the local
// socket reads. One message at the attachment ceiling travels inside a single
// session.send, so the local server holds one with room to spare, while the
// server a paired device reaches keeps gateway.DefaultMaxBodyBytes.
const localRPCBodyBytes = 48 << 20

// Where the images of the transcripts live and how they are stored.
const (
	// attachmentDirName is the folder of the images inside the data directory.
	// Every session keeps its own folder in it, named after the session.
	attachmentDirName = "attachments"
	// attachmentDirPerm and attachmentFilePerm keep the images readable by the
	// daemon user alone.
	attachmentDirPerm  = 0o700
	attachmentFilePerm = 0o600
	// attachmentIDBytes is how many bytes of the content hash name one image.
	attachmentIDBytes = 16
	// attachmentTempPattern names the scratch file an image is written to
	// before it is renamed into place. os.CreateTemp makes the name unique,
	// so two sends of the same image never write the same scratch file.
	attachmentTempPattern = ".upload-*"
	// maxAttachmentSessionIDBytes bounds the id of a session that names a
	// folder.
	maxAttachmentSessionIDBytes = 64
)

// The image formats the daemon accepts.
const (
	mimePNG  = "image/png"
	mimeJPEG = "image/jpeg"
	mimeGIF  = "image/gif"
	mimeWebP = "image/webp"
)

// errNoSuchAttachment reports an attachment id a session does not hold.
var errNoSuchAttachment = errors.New("the session holds no image of that name")

// errNotRaster is the sniff of bytes that are not a PNG, JPEG, GIF or WebP.
// Another accepted format may still take them. A damaged header of those four
// is not this error: that file is refused outright.
var errNotRaster = errors.New("not a raster image")

// errNotAFolderName reports a session id that can not name a folder of its own
// inside the attachment folder.
var errNotAFolderName = errors.New("the session id can not name an attachment folder")

// storeMessage stores the images of one message and then the message that
// names them.
//
// Both steps happen under one hold of attachmentMu, so the images a message
// points at can not be taken back out by the cleanup of another send or by the
// deletion of a session's folder while the message is written. A send that
// fails after the images were stored removes what it stored, and only what it
// stored itself.
func (d *Daemon) storeMessage(in client.SessionSend) (client.SessionMessage, error) {
	in.SessionID = strings.TrimSpace(in.SessionID)
	d.attachmentMu.Lock()
	defer d.attachmentMu.Unlock()
	refs, created, err := d.stageAttachmentsLocked(in.SessionID, in.Attachments)
	if err != nil {
		return client.SessionMessage{}, err
	}
	message, err := d.sessions.Send(in, refs)
	if err != nil {
		removeFiles(created)
		return client.SessionMessage{}, err
	}
	return message, nil
}

// stageAttachmentsLocked validates the images of one send and stores them in
// the folder of the session that sends them. The caller holds attachmentMu. It
// answers the references the transcript keeps and the files this call created,
// which a send that fails removes again.
//
// Nothing the caller wrote about an image is trusted: the bytes are the only
// input, the format is read from them, and no path is ever taken from the
// caller. Every image is checked before the first one is written, so a refused
// message stores nothing.
func (d *Daemon) stageAttachmentsLocked(sessionID string, drafts []client.SessionAttachmentDraft) ([]client.SessionAttachment, []string, error) {
	if len(drafts) == 0 {
		return nil, nil, nil
	}
	if len(drafts) > maxAttachmentsPerMessage {
		return nil, nil, fmt.Errorf("a message carries at most %d attachments, and this one has %d", maxAttachmentsPerMessage, len(drafts))
	}
	dir, err := d.attachmentSessionDir(sessionID)
	if err != nil {
		return nil, nil, err
	}
	refs := make([]client.SessionAttachment, 0, len(drafts))
	stored := make([][]byte, 0, len(drafts))
	total := 0
	for _, draft := range drafts {
		data, ref, err := decodeAttachment(draft)
		if err != nil {
			return nil, nil, err
		}
		total += len(data)
		if total > maxAttachmentTotalBytes {
			return nil, nil, fmt.Errorf("the attachments of a message take at most %s, and these take more", humanBytes(maxAttachmentTotalBytes))
		}
		refs = append(refs, ref)
		stored = append(stored, data)
	}
	created := make([]string, 0, len(refs))
	for i, ref := range refs {
		path := filepath.Join(dir, ref.ID)
		added, err := writeAttachmentFile(dir, path, stored[i])
		if err != nil {
			removeFiles(created)
			return nil, nil, err
		}
		if added {
			created = append(created, path)
		}
	}
	return refs, created, nil
}

// decodeAttachment reads one attachment of a send. It answers the bytes and
// the reference the transcript keeps. The name is a label, never a path the
// daemon opens, and the MIME hint never overrides a format the bytes decided.
func decodeAttachment(draft client.SessionAttachmentDraft) ([]byte, client.SessionAttachment, error) {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(draft.Data))
	if err != nil {
		return nil, client.SessionAttachment{}, errors.New("an attachment of this message is not valid base64")
	}
	if len(data) == 0 {
		return nil, client.SessionAttachment{}, errors.New("an attachment of this message is empty")
	}
	if len(data) > maxAttachmentBytes {
		return nil, client.SessionAttachment{}, fmt.Errorf("an attachment of this message is %s; one attachment may be at most %s", humanBytes(len(data)), humanBytes(maxAttachmentBytes))
	}
	name, err := cleanAttachmentName(draft.Name)
	if err != nil {
		return nil, client.SessionAttachment{}, err
	}
	sniffed, err := sniffAttachment(data, name, draft.MIMEType)
	if err != nil {
		return nil, client.SessionAttachment{}, err
	}
	if sniffed.kind == kindImage && sniffed.width > 0 {
		if sniffed.width > maxAttachmentSide || sniffed.height > maxAttachmentSide || sniffed.width*sniffed.height > maxAttachmentPixels {
			return nil, client.SessionAttachment{}, fmt.Errorf("an image of this message is %dx%d pixels; the limit is %d pixels a side and %d megapixels", sniffed.width, sniffed.height, maxAttachmentSide, maxAttachmentPixels>>20)
		}
	}
	return data, client.SessionAttachment{
		ID: attachmentID(data), Name: name, MIMEType: sniffed.mime, Bytes: len(data), Width: sniffed.width, Height: sniffed.height,
	}, nil
}

// draftsIncludeImage reports whether any draft is an image the daemon would
// store. A draft that fails validation is left for storeMessage to refuse, so
// this check does not invent a second error for the same bytes.
func draftsIncludeImage(drafts []client.SessionAttachmentDraft) bool {
	for _, draft := range drafts {
		_, attachment, err := decodeAttachment(draft)
		if err != nil {
			continue
		}
		if strings.HasPrefix(attachment.MIMEType, "image/") {
			return true
		}
	}
	return false
}

// transcriptFiles lists attachment names for a handoff brief. Unnamed images
// stay on the image count alone, so an older transcript keeps its "N images
// attached" note. A name, or a file that is not an image, is listed.
func transcriptFiles(attachments []client.SessionAttachment) []string {
	if len(attachments) == 0 {
		return nil
	}
	list := false
	for _, attachment := range attachments {
		if attachment.Name != "" || !strings.HasPrefix(attachment.MIMEType, "image/") {
			list = true
			break
		}
	}
	if !list {
		return nil
	}
	files := make([]string, 0, len(attachments))
	for _, attachment := range attachments {
		if attachment.Name != "" {
			files = append(files, attachment.Name)
			continue
		}
		if strings.HasPrefix(attachment.MIMEType, "image/") {
			files = append(files, "image")
			continue
		}
		files = append(files, "file")
	}
	return files
}

// attachmentID names an image by its content, so the same image of one session
// is stored once.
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
	return "", 0, 0, errNotRaster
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
		out = append(out, orchestrator.SessionAttachment{ID: attachment.ID, Name: attachment.Name, MIMEType: attachment.MIMEType})
	}
	return out
}

// attachmentDir is the folder of every stored image.
func (d *Daemon) attachmentDir() string {
	return filepath.Join(filepath.Dir(d.sessions.path), attachmentDirName)
}

// attachmentSessionDir answers the folder of one session's images.
func (d *Daemon) attachmentSessionDir(sessionID string) (string, error) {
	if !folderSafeSessionID(sessionID) {
		return "", fmt.Errorf("%w: %q", errNotAFolderName, sessionID)
	}
	return filepath.Join(d.attachmentDir(), sessionID), nil
}

// folderSafeSessionID reports whether a session id can name a folder of its
// own: the letters, digits and dashes session ids are made of, and never a
// name a path would read as a folder of its own or of its parent.
func folderSafeSessionID(id string) bool {
	if id == "" || len(id) > maxAttachmentSessionIDBytes {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// attachmentPath returns the file of one image of one session. The id is
// checked to be an id this daemon makes and the session to be one that can
// name a folder, so neither can reach outside the session's own folder.
func (d *Daemon) attachmentPath(sessionID, id string) (string, error) {
	if len(id) != 2*attachmentIDBytes || strings.Trim(id, "0123456789abcdef") != "" {
		return "", fmt.Errorf("%w: %q", errNoSuchAttachment, id)
	}
	dir, err := d.attachmentSessionDir(sessionID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id), nil
}

// writeAttachmentFile stores one image in the folder of its session and
// reports whether it was new. The bytes go to a scratch file of a name no
// other send can pick and are renamed into place, so a reader never sees half
// an image and two sends of the same picture never write the same scratch
// file.
func writeAttachmentFile(dir, path string, data []byte) (bool, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode().IsRegular() {
			return false, nil
		}
		// Something that is not the image itself, such as a link: it goes and
		// the image is stored again.
		if err := os.Remove(path); err != nil {
			return false, fmt.Errorf("honeycombd: store an image: %w", err)
		}
	}
	if err := os.MkdirAll(dir, attachmentDirPerm); err != nil {
		return false, fmt.Errorf("honeycombd: create the attachment folder: %w", err)
	}
	scratch, err := os.CreateTemp(dir, attachmentTempPattern)
	if err != nil {
		return false, fmt.Errorf("honeycombd: store an image: %w", err)
	}
	scratchName := scratch.Name()
	fail := func(err error) (bool, error) {
		_ = scratch.Close()
		_ = os.Remove(scratchName)
		return false, err
	}
	if _, err := scratch.Write(data); err != nil {
		return fail(fmt.Errorf("honeycombd: store an image: %w", err))
	}
	if err := scratch.Chmod(attachmentFilePerm); err != nil {
		return fail(fmt.Errorf("honeycombd: store an image: %w", err))
	}
	if err := scratch.Close(); err != nil {
		_ = os.Remove(scratchName)
		return false, fmt.Errorf("honeycombd: store an image: %w", err)
	}
	if err := os.Rename(scratchName, path); err != nil {
		_ = os.Remove(scratchName)
		return false, fmt.Errorf("honeycombd: store an image: %w", err)
	}
	return true, nil
}

// removeFiles deletes the files it is given. os.Remove takes out a link itself
// and never what it points at, so a cleanup can not reach outside the folder
// it was handed. Errors are dropped: it only cleans up after a failure that was
// reported already.
func removeFiles(paths []string) {
	for _, path := range paths {
		_ = os.Remove(path)
	}
}

// humanBytes renders a size the way the message of a limit says it.
func humanBytes(size int) string {
	if size >= 1<<20 {
		return fmt.Sprintf("%.2f MB", float64(size)/(1<<20))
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

// attachmentData reads one image a session holds, out of the folder of that
// session alone.
func (d *Daemon) attachmentData(sessionID, attachmentID string) (client.SessionAttachment, []byte, error) {
	attachment, err := d.attachmentOf(sessionID, attachmentID)
	if err != nil {
		return client.SessionAttachment{}, nil, err
	}
	path, err := d.attachmentPath(sessionID, attachment.ID)
	if err != nil {
		return client.SessionAttachment{}, nil, err
	}
	d.attachmentMu.Lock()
	defer d.attachmentMu.Unlock()
	info, err := os.Lstat(path)
	if err != nil {
		return client.SessionAttachment{}, nil, fmt.Errorf("honeycombd: read an image of session %s: %w", sessionID, err)
	}
	if !info.Mode().IsRegular() {
		// A link or a folder where the image should be is not an image this
		// daemon stored, and is never followed.
		return client.SessionAttachment{}, nil, fmt.Errorf("%w: %s", errNoSuchAttachment, attachmentID)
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
	path, err := s.d.attachmentPath(id, attachment.ID)
	if err != nil {
		return agentsession.Attachment{}, err
	}
	return agentsession.Attachment{
		ID: attachment.ID, Name: attachment.Name, MIMEType: attachment.MIMEType,
		Kind: kindOfStoredMIME(attachment.MIMEType), Data: data, Path: path,
	}, nil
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

// forgetSessionUsage drops the usage a deleted session reported. The quota
// reading of a session outlives no session: keeping it makes a deleted session
// count as context pressure forever, and the rules that warn about a window
// never free of it.
func (d *Daemon) forgetSessionUsage(sessionID string) {
	if d.readModels == nil {
		return
	}
	d.readModels.ForgetUsageSnapshot(sessionID)
}

// dropSessionAttachments removes the folder of images of a session that was
// just deleted. The folder belongs to that session alone, so an image another
// session holds is never touched; only the entries inside are removed, and a
// link goes itself, never the file it points at.
func (d *Daemon) dropSessionAttachments(sessionID string) {
	dir, err := d.attachmentSessionDir(sessionID)
	if err != nil {
		return
	}
	d.attachmentMu.Lock()
	defer d.attachmentMu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
	_ = os.Remove(dir)
}

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// attachmentFixture is a daemon with a transcript store and nothing else: the
// images of a transcript need no socket, so these tests drive the store
// directly.
type attachmentFixture struct {
	daemon *Daemon
	dir    string
}

// newAttachmentFixture opens a data directory of the test's own.
func newAttachmentFixture(t *testing.T) *attachmentFixture {
	t.Helper()
	dir := t.TempDir()
	return &attachmentFixture{daemon: &Daemon{sessions: openTestSessions(t, dir)}, dir: dir}
}

// reopen reads the same data directory again, the way a daemon that starts
// again does.
func (f *attachmentFixture) reopen(t *testing.T) *attachmentFixture {
	t.Helper()
	return &attachmentFixture{daemon: &Daemon{sessions: openTestSessions(t, f.dir)}, dir: f.dir}
}

// openTestSessions loads the transcript store of a data directory.
func openTestSessions(t *testing.T, dir string) *sessionStore {
	t.Helper()
	store, err := loadSessions(filepath.Join(dir, sessionsFileName), time.Now)
	if err != nil {
		t.Fatalf("loadSessions() error = %v", err)
	}
	return store
}

// session registers one session and answers its id.
func (f *attachmentFixture) session(t *testing.T) string {
	t.Helper()
	created, err := f.daemon.sessions.Create(client.SessionCreate{ProjectID: "project-1", Title: "Studio"})
	if err != nil {
		t.Fatalf("sessions.Create() error = %v", err)
	}
	return created.ID
}

// image stores one image and appends the message that carries it.
func (f *attachmentFixture) image(t *testing.T, sessionID, text string, data []byte) client.SessionMessage {
	t.Helper()
	attachments, _, err := f.daemon.stageAttachments(sessionID, []client.SessionAttachmentDraft{draft(data)})
	if err != nil {
		t.Fatalf("stageAttachments() error = %v", err)
	}
	message, err := f.daemon.sessions.Send(client.SessionSend{
		SessionID: sessionID, Role: client.SessionRoleUser, Text: text,
	}, attachments)
	if err != nil {
		t.Fatalf("sessions.Send() error = %v", err)
	}
	return message
}

// TestStoredImagesAreReadBackWithTheirBytes pins the store: the transcript holds
// the reference, the bytes live in the attachment folder of the data directory
// with the permissions of a private file, and session.attachment answers them.
func TestStoredImagesAreReadBackWithTheirBytes(t *testing.T) {
	f := newAttachmentFixture(t)
	sessionID := f.session(t)
	sent := tinyPNG(t)
	message := f.image(t, sessionID, "look", sent)
	if len(message.Attachments) != 1 {
		t.Fatalf("message = %+v, want one image", message)
	}
	attachment := message.Attachments[0]
	if attachment.MIMEType != "image/png" || attachment.Bytes != len(sent) || attachment.Width != 2 || attachment.Height != 1 {
		t.Fatalf("attachment = %+v, want the PNG that was stored", attachment)
	}
	path, err := f.daemon.attachmentPath(attachment.ID)
	if err != nil {
		t.Fatalf("attachmentPath() error = %v", err)
	}
	if want := filepath.Join(f.dir, attachmentDirName, attachment.ID); path != want {
		t.Fatalf("attachmentPath() = %q, want %q", path, want)
	}
	if filepath.Dir(path) != filepath.Join(f.dir, attachmentDirName) {
		t.Fatal("an image was stored outside the attachment folder of the data directory")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if perm := info.Mode().Perm(); perm != attachmentFilePerm {
		t.Errorf("image permissions = %o, want %o", perm, attachmentFilePerm)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != attachmentDirPerm {
		t.Errorf("attachment folder permissions = %o, want %o", perm, attachmentDirPerm)
	}

	answer, err := f.daemon.handleSessionAttachment(t.Context(), jsonParams(t, map[string]string{
		"sessionId": sessionID, "attachmentId": attachment.ID,
	}))
	if err != nil {
		t.Fatalf("session.attachment error = %v", err)
	}
	got, ok := answer.(client.SessionAttachmentData)
	if !ok {
		t.Fatalf("session.attachment answered %T, want client.SessionAttachmentData", answer)
	}
	raw, err := base64.StdEncoding.DecodeString(got.Data)
	if err != nil {
		t.Fatalf("decode the answer: %v", err)
	}
	if !bytes.Equal(raw, sent) {
		t.Fatalf("session.attachment answered %d bytes, want the %d bytes that were sent", len(raw), len(sent))
	}
	if got.Attachment.ID != attachment.ID || got.SessionID != sessionID {
		t.Fatalf("session.attachment = %+v", got)
	}
}

// TestTheSameImageIsStoredOnce pins that an image is named by its content, so a
// picture sent twice takes one file.
func TestTheSameImageIsStoredOnce(t *testing.T) {
	f := newAttachmentFixture(t)
	first, second := f.session(t), f.session(t)
	sent := tinyPNG(t)
	one := f.image(t, first, "look", sent)
	two := f.image(t, second, "look again", sent)
	if one.Attachments[0].ID != two.Attachments[0].ID {
		t.Fatalf("the same image got two names: %q and %q", one.Attachments[0].ID, two.Attachments[0].ID)
	}
	entries, err := os.ReadDir(filepath.Join(f.dir, attachmentDirName))
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("the attachment folder holds %d files, want the one image", len(entries))
	}
}

// TestAnImageIsOnlyReadInsideTheSessionThatHoldsIt pins the rule of
// session.attachment: the id must name an image the transcript of that session
// holds, so a caller can not read the images of another session, and no id can
// leave the attachment folder.
func TestAnImageIsOnlyReadInsideTheSessionThatHoldsIt(t *testing.T) {
	f := newAttachmentFixture(t)
	first, second := f.session(t), f.session(t)
	message := f.image(t, first, "look", tinyPNG(t))
	id := message.Attachments[0].ID

	sneaky := filepath.Join("..", "probe")
	for _, attachmentID := range []string{
		id + string(filepath.Separator) + ".." + string(filepath.Separator) + id,
		sneaky,
		"../../" + sessionsFileName,
		id[:len(id)-1],
		"",
	} {
		_, err := f.daemon.handleSessionAttachment(t.Context(), jsonParams(t, map[string]string{
			"sessionId": first, "attachmentId": attachmentID,
		}))
		if err == nil {
			t.Fatalf("session.attachment accepted the id %q, want a refusal", attachmentID)
		}
	}
	if _, err := f.daemon.handleSessionAttachment(t.Context(), jsonParams(t, map[string]string{
		"sessionId": second, "attachmentId": id,
	})); err == nil {
		t.Fatal("session.attachment answered an image of another session")
	}
	if _, err := f.daemon.handleSessionAttachment(t.Context(), jsonParams(t, map[string]string{
		"sessionId": "session-404", "attachmentId": id,
	})); err == nil {
		t.Fatal("session.attachment answered an image of a session that does not exist")
	}
}

// TestTheImagesOfASessionGoWithIt pins that deleting a session deletes the
// images only its transcript held, and that an image another session also holds
// stays.
func TestTheImagesOfASessionGoWithIt(t *testing.T) {
	f := newAttachmentFixture(t)
	first, second := f.session(t), f.session(t)
	shared := tinyPNG(t)
	own := append(tinyPNG(t), bytes.Repeat([]byte{7}, 64)...)
	// One image the first session shares with the second, and one only it holds.
	f.image(t, first, "look", shared)
	f.image(t, first, "and this", own)
	f.image(t, second, "look", shared)
	sharedID, ownID := attachmentIDOf(t, f, first, shared), attachmentIDOf(t, f, first, own)

	held := f.daemon.attachmentIDs(first)
	if _, err := f.daemon.sessions.Delete(first); err != nil {
		t.Fatalf("sessions.Delete() error = %v", err)
	}
	f.daemon.dropSessionAttachments(held)

	ownPath, err := f.daemon.attachmentPath(ownID)
	if err != nil {
		t.Fatalf("attachmentPath() error = %v", err)
	}
	if _, err := os.Stat(ownPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the image of the deleted session = %v, want it gone", err)
	}
	sharedPath, err := f.daemon.attachmentPath(sharedID)
	if err != nil {
		t.Fatalf("attachmentPath() error = %v", err)
	}
	if _, err := os.Stat(sharedPath); err != nil {
		t.Errorf("the image the other session still holds = %v, want it kept", err)
	}
}

// attachmentIDOf answers the id the session holds for the image with data.
func attachmentIDOf(t *testing.T, f *attachmentFixture, sessionID string, data []byte) string {
	t.Helper()
	messages, err := f.daemon.sessions.Messages(sessionID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	want := attachmentID(data)
	for _, message := range messages {
		for _, attachment := range message.Attachments {
			if attachment.ID == want {
				return want
			}
		}
	}
	t.Fatalf("session %s holds no image %s", sessionID, want)
	return ""
}

// TestImagesSurviveARestart pins that a transcript read again from the data
// directory still names images whose bytes are there, which is what a user
// reopening the app sees.
func TestImagesSurviveARestart(t *testing.T) {
	f := newAttachmentFixture(t)
	sessionID := f.session(t)
	sent := tinyPNG(t)
	message := f.image(t, sessionID, "look", sent)
	reopened := f.reopen(t)

	messages, err := reopened.daemon.sessions.Messages(sessionID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 1 || len(messages[0].Attachments) != 1 || messages[0].Attachments[0] != message.Attachments[0] {
		t.Fatalf("transcript after the restart = %+v, want the message with its image", messages)
	}
	attachment, data, err := reopened.daemon.attachmentData(sessionID, messages[0].Attachments[0].ID)
	if err != nil {
		t.Fatalf("attachmentData() error = %v", err)
	}
	if !bytes.Equal(data, sent) || attachment.MIMEType != "image/png" {
		t.Fatalf("the image after the restart = %s of %d bytes, want the stored PNG", attachment.MIMEType, len(data))
	}
}

// TestImagesOverTheLimitsAreRefused pins every limit of a send with a sentence
// about the limit it went over, and that a refusal stores nothing.
func TestImagesOverTheLimitsAreRefused(t *testing.T) {
	f := newAttachmentFixture(t)
	sessionID := f.session(t)
	big := append(tinyPNG(t), bytes.Repeat([]byte{9}, maxAttachmentBytes)...)
	tooMany := make([]client.SessionAttachmentDraft, 0, maxAttachmentsPerMessage+1)
	for range maxAttachmentsPerMessage + 1 {
		tooMany = append(tooMany, draft(tinyPNG(t)))
	}
	overTotal := make([]client.SessionAttachmentDraft, 0, maxAttachmentsPerMessage)
	for i := range maxAttachmentsPerMessage {
		overTotal = append(overTotal, draft(append(tinyPNG(t), bytes.Repeat([]byte{byte(i)}, 150<<10)...)))
	}
	cases := []struct {
		name   string
		drafts []client.SessionAttachmentDraft
		want   string
	}{
		{name: "too large", drafts: []client.SessionAttachmentDraft{draft(big)}, want: "384 KB"},
		{name: "too many", drafts: tooMany, want: "at most 4 images"},
		{name: "too much together", drafts: overTotal, want: "take at most 512 KB"},
		{name: "not an image", drafts: []client.SessionAttachmentDraft{draft([]byte("a text file that claims to be a png"))}, want: "only PNG, JPEG, GIF and WebP images are accepted"},
		{name: "not base64", drafts: []client.SessionAttachmentDraft{{Data: "not base64!"}}, want: "not valid base64"},
		{name: "empty", drafts: []client.SessionAttachmentDraft{{Data: ""}}, want: "empty"},
		{name: "enormous", drafts: []client.SessionAttachmentDraft{draft(pngHeaderOnly(t, 20000, 20000))}, want: "pixels"},
		{name: "narrow and tall", drafts: []client.SessionAttachmentDraft{draft(pngHeaderOnly(t, 1, maxAttachmentSide+1))}, want: "pixels"},
		{name: "too many pixels", drafts: []client.SessionAttachmentDraft{draft(pngHeaderOnly(t, maxAttachmentSide, maxAttachmentSide))}, want: "pixels"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, _, err := f.daemon.stageAttachments(sessionID, testCase.drafts)
			if err == nil {
				t.Fatal("stageAttachments() accepted the images, want a refusal")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("stageAttachments() error = %v, want a sentence about %q", err, testCase.want)
			}
		})
	}
	if entries, err := os.ReadDir(filepath.Join(f.dir, attachmentDirName)); err == nil && len(entries) != 0 {
		t.Fatalf("the attachment folder holds %d files after refused sends, want none", len(entries))
	}
}

// TestAFormatIsReadFromTheBytesNotFromTheName pins that only the bytes decide
// the format: a PNG with the name of a text file is a PNG, and a text file with
// the name of a PNG is refused.
func TestAFormatIsReadFromTheBytesNotFromTheName(t *testing.T) {
	f := newAttachmentFixture(t)
	sessionID := f.session(t)
	_, stored, err := decodeAttachment(draft(tinyPNG(t)))
	if err != nil {
		t.Fatalf("decodeAttachment() error = %v", err)
	}
	if stored.MIMEType != "image/png" {
		t.Fatalf("the type of the bytes = %q, want image/png", stored.MIMEType)
	}
	if _, _, err := decodeAttachment(client.SessionAttachmentDraft{Data: base64.StdEncoding.EncodeToString([]byte("hello world"))}); err == nil {
		t.Fatal("decodeAttachment() accepted text, want a refusal")
	}
	if _, _, err := f.daemon.stageAttachments(sessionID, []client.SessionAttachmentDraft{draft(append([]byte("GIF89a"), make([]byte, 4)...))}); err == nil {
		t.Fatal("stageAttachments() accepted a truncated GIF header, want a refusal")
	}
}

// TestSniffImageReadsEveryAcceptedFormat pins the formats the daemon takes and
// the size it reads out of them. WebP is read from its header, because the
// standard library has no decoder for it.
func TestSniffImageReadsEveryAcceptedFormat(t *testing.T) {
	cases := []struct {
		name          string
		data          []byte
		mimeType      string
		width, height int
	}{
		{name: "png", data: tinyPNG(t), mimeType: "image/png", width: 2, height: 1},
		{name: "webp lossy", data: webpHeader("VP8 ", 400, 300), mimeType: "image/webp", width: 400, height: 300},
		{name: "webp lossless", data: webpHeader("VP8L", 640, 480), mimeType: "image/webp", width: 640, height: 480},
		{name: "webp extended", data: webpHeader("VP8X", 1000, 900), mimeType: "image/webp", width: 1000, height: 900},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			mimeType, width, height, err := sniffImage(testCase.data)
			if err != nil {
				t.Fatalf("sniffImage() error = %v", err)
			}
			if mimeType != testCase.mimeType || width != testCase.width || height != testCase.height {
				t.Fatalf("sniffImage() = %s %dx%d, want %s %dx%d", mimeType, width, height, testCase.mimeType, testCase.width, testCase.height)
			}
		})
	}
	for _, truncated := range [][]byte{
		[]byte("RIFF\x00\x00\x00\x00WEBPVP8 "),
		webpHeader("VP8 ", 10, 10)[:28],
		webpHeader("VP8L", 10, 10)[:23],
		webpHeader("VP8X", 10, 10)[:28],
	} {
		if mimeType, width, height, err := sniffImage(truncated); err == nil {
			t.Errorf("sniffImage() = %s %dx%d, want a refusal for a header with no size", mimeType, width, height)
		}
	}
}

// TestOneSendFitsTheLocalRPCBody pins the arithmetic behind the image limits:
// the images of a message travel inside session.send as base64, and the local
// RPC reads at most 1 MiB of request body, so a message at every limit has to
// fit there.
func TestOneSendFitsTheLocalRPCBody(t *testing.T) {
	encoded := base64.StdEncoding.EncodedLen(maxAttachmentTotalBytes)
	if encoded+maxMessageBytes+4096 > 1<<20 {
		t.Fatalf("a message at every limit takes %d bytes, want at most the 1 MiB of a local RPC request", encoded+maxMessageBytes+4096)
	}
	if maxAttachmentsPerMessage*maxAttachmentBytes < maxAttachmentTotalBytes {
		t.Fatal("the per image limit and the count can never reach the total limit")
	}
	if maxAttachmentTotalBytes > maxAttachmentsPerMessage*maxAttachmentBytes {
		t.Fatal("the total limit is larger than the count of images at the per image limit allows")
	}
}

// jsonParams encodes request params, the shape a handler reads.
func jsonParams(t *testing.T, params any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("encode the params: %v", err)
	}
	return raw
}

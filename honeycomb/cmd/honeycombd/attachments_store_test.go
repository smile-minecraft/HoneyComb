package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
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
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// session registers one session and answers its id.
func (f *attachmentFixture) session(t *testing.T) string {
	t.Helper()
	created, err := f.daemon.sessions.Reserve(client.SessionCreate{ProjectID: "project-1", Title: "Studio"})
	if err != nil {
		t.Fatalf("sessions.Reserve() error = %v", err)
	}
	if _, _, err := f.daemon.sessions.Add(created, nil); err != nil {
		t.Fatalf("sessions.Add() error = %v", err)
	}
	return created.ID
}

// image stores one image and appends the message that carries it, through
// the one call a send takes: the images and the message naming them are put
// in place under the same hold, as session.send does.
func (f *attachmentFixture) image(t *testing.T, sessionID, text string, data []byte) client.SessionMessage {
	t.Helper()
	return f.send(t, client.SessionSend{
		SessionID: sessionID, Role: client.SessionRoleUser, Text: text,
		Attachments: []client.SessionAttachmentDraft{draft(data)},
	})
}

// send stores one message with its images and answers the stored message.
func (f *attachmentFixture) send(t *testing.T, in client.SessionSend) client.SessionMessage {
	t.Helper()
	message, err := f.daemon.storeMessage(in)
	if err != nil {
		t.Fatalf("storeMessage() error = %v", err)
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
	path, err := f.daemon.attachmentPath(sessionID, attachment.ID)
	if err != nil {
		t.Fatalf("attachmentPath() error = %v", err)
	}
	if want := filepath.Join(f.dir, attachmentDirName, sessionID, attachment.ID); path != want {
		t.Fatalf("attachmentPath() = %q, want %q", path, want)
	}
	if filepath.Dir(path) != filepath.Join(f.dir, attachmentDirName, sessionID) {
		t.Fatalf("an image was stored in %q, want the folder of the session that sent it", filepath.Dir(path))
	}
	// Windows has no POSIX permission bits: it synthesises them from the
	// read-only bit, so 0600 and 0700 read back as 0666 and 0777 there. The
	// folder lives in the user's data directory either way, so only the files
	// and folders themselves are checked, and always that they exist.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if !info.Mode().IsRegular() {
		t.Errorf("the stored image is %v, want a regular file", info.Mode())
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if !dirInfo.IsDir() {
		t.Errorf("the folder of the session is %v, want a folder", dirInfo.Mode())
	}
	rootInfo, err := os.Stat(filepath.Join(f.dir, attachmentDirName))
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if !rootInfo.IsDir() {
		t.Errorf("the attachment root is %v, want a folder", rootInfo.Mode())
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != attachmentFilePerm {
			t.Errorf("image permissions = %o, want %o", perm, attachmentFilePerm)
		}
		if perm := dirInfo.Mode().Perm(); perm != attachmentDirPerm {
			t.Errorf("attachment folder permissions = %o, want %o", perm, attachmentDirPerm)
		}
		if perm := rootInfo.Mode().Perm(); perm != attachmentDirPerm {
			t.Errorf("attachment root permissions = %o, want %o", perm, attachmentDirPerm)
		}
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

// TestTheSameImageIsStoredOncePerSession pins that an image is named by its
// content: a picture sent twice in one session takes one file, and a second
// session keeps a copy of its own in the folder of that session.
func TestTheSameImageIsStoredOncePerSession(t *testing.T) {
	f := newAttachmentFixture(t)
	first, second := f.session(t), f.session(t)
	sent := tinyPNG(t)
	one := f.image(t, first, "look", sent)
	again := f.image(t, first, "look again", sent)
	two := f.image(t, second, "look", sent)
	if one.Attachments[0].ID != again.Attachments[0].ID || one.Attachments[0].ID != two.Attachments[0].ID {
		t.Fatalf("the same image got two names: %q, %q and %q",
			one.Attachments[0].ID, again.Attachments[0].ID, two.Attachments[0].ID)
	}
	for _, sessionID := range []string{first, second} {
		entries, err := os.ReadDir(filepath.Join(f.dir, attachmentDirName, sessionID))
		if err != nil {
			t.Fatalf("ReadDir() error = %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("session %s holds %d files, want the one image", sessionID, len(entries))
		}
	}
	roots, err := os.ReadDir(filepath.Join(f.dir, attachmentDirName))
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(roots) != 2 {
		t.Fatalf("the attachment folder holds %d entries, want one folder per session", len(roots))
	}
	for _, entry := range roots {
		if !entry.IsDir() {
			t.Fatalf("the attachment folder holds %q, want folders named after sessions", entry.Name())
		}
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
	// A session id that can not name a folder inside the attachment folder is
	// refused, so no session id reaches outside it.
	for _, sessionID := range []string{
		"..",
		"../" + first,
		".." + string(filepath.Separator) + first,
		first + string(filepath.Separator) + "..",
		"",
		strings.Repeat("s", maxAttachmentSessionIDBytes+1),
	} {
		if _, err := f.daemon.handleSessionAttachment(t.Context(), jsonParams(t, map[string]string{
			"sessionId": sessionID, "attachmentId": id,
		})); err == nil {
			t.Fatalf("session.attachment accepted the session id %q, want a refusal", sessionID)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, "probe")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat() of a file outside the attachment folder = %v, want nothing written there", err)
	}
	if _, err := f.daemon.handleSessionAttachment(t.Context(), jsonParams(t, map[string]string{
		"sessionId": "session-404", "attachmentId": id,
	})); err == nil {
		t.Fatal("session.attachment answered an image of a session that does not exist")
	}
}

// TestTheImagesOfASessionGoWithIt pins that deleting a session deletes the
// folder of images of that session alone: an image another session also holds
// stays, and a link placed in the deleted folder goes itself instead of taking
// the file it points at with it.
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

	// Something outside the attachment folder that a link inside it points at,
	// to pin that deleting the folder does not follow a link out of it.
	outside := filepath.Join(f.dir, "outside.txt")
	if err := os.WriteFile(outside, []byte("keep me"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	firstDir, err := f.daemon.attachmentSessionDir(first)
	if err != nil {
		t.Fatalf("attachmentSessionDir() error = %v", err)
	}
	// Making a link needs a privilege Windows does not grant every account, so
	// a machine that refuses one has no link to check and the rest of the test
	// still runs.
	linked := os.Symlink(outside, filepath.Join(firstDir, "link")) == nil

	if _, err := f.daemon.sessions.Delete(first); err != nil {
		t.Fatalf("sessions.Delete() error = %v", err)
	}
	f.daemon.dropSessionAttachments(first)

	ownPath, err := f.daemon.attachmentPath(first, ownID)
	if err != nil {
		t.Fatalf("attachmentPath() error = %v", err)
	}
	if _, err := os.Stat(ownPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the image of the deleted session = %v, want it gone", err)
	}
	if _, err := os.Stat(firstDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder of the deleted session = %v, want it gone", err)
	}
	if linked {
		if got, err := os.ReadFile(outside); err != nil || string(got) != "keep me" {
			t.Errorf("the file a link in the deleted folder pointed at = %q (err %v), want it kept", got, err)
		}
	}
	sharedPath, err := f.daemon.attachmentPath(second, sharedID)
	if err != nil {
		t.Fatalf("attachmentPath() error = %v", err)
	}
	if _, err := os.Stat(sharedPath); err != nil {
		t.Errorf("the image the other session still holds = %v, want it kept", err)
	}
	_, data, err := f.daemon.attachmentData(second, sharedID)
	if err != nil || !bytes.Equal(data, shared) {
		t.Errorf("the image the other session reads = %d bytes (err %v), want the %d bytes that were sent", len(data), err, len(shared))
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
	big := append(tinyPNG(t), bytes.Repeat([]byte{9}, maxAttachmentBytes+(256<<10))...)
	tooMany := make([]client.SessionAttachmentDraft, 0, maxAttachmentsPerMessage+1)
	for range maxAttachmentsPerMessage + 1 {
		tooMany = append(tooMany, draft(tinyPNG(t)))
	}
	// Every image is inside the per image limit, and together they are over the
	// total limit of one message.
	perImage := maxAttachmentTotalBytes/maxAttachmentsPerMessage + (256 << 10)
	if perImage >= maxAttachmentBytes {
		t.Fatalf("the per image limit %d leaves no room to go over the total limit %d without going over an image first", maxAttachmentBytes, maxAttachmentTotalBytes)
	}
	overTotal := make([]client.SessionAttachmentDraft, 0, maxAttachmentsPerMessage)
	for i := range maxAttachmentsPerMessage {
		overTotal = append(overTotal, draft(append(tinyPNG(t), bytes.Repeat([]byte{byte(i)}, perImage-len(tinyPNG(t)))...)))
	}
	cases := []struct {
		name   string
		drafts []client.SessionAttachmentDraft
		want   string
	}{
		{name: "too large", drafts: []client.SessionAttachmentDraft{draft(big)}, want: "one attachment may be at most " + humanBytes(maxAttachmentBytes)},
		{name: "too many", drafts: tooMany, want: fmt.Sprintf("at most %d attachments", maxAttachmentsPerMessage)},
		{name: "too much together", drafts: overTotal, want: "take at most " + humanBytes(maxAttachmentTotalBytes)},
		{name: "not a known file", drafts: []client.SessionAttachmentDraft{draft([]byte{0x00, 0x01, 0x02, 0xff, 0xfe})}, want: "this file type is not accepted"},
		{name: "not base64", drafts: []client.SessionAttachmentDraft{{Data: "not base64!"}}, want: "not valid base64"},
		{name: "empty", drafts: []client.SessionAttachmentDraft{{Data: ""}}, want: "empty"},
		{name: "enormous", drafts: []client.SessionAttachmentDraft{draft(pngHeaderOnly(t, 20000, 20000))}, want: "pixels"},
		{name: "narrow and tall", drafts: []client.SessionAttachmentDraft{draft(pngHeaderOnly(t, 1, maxAttachmentSide+1))}, want: "pixels"},
		{name: "too many pixels", drafts: []client.SessionAttachmentDraft{draft(pngHeaderOnly(t, maxAttachmentSide, maxAttachmentSide))}, want: "pixels"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := f.daemon.storeMessage(client.SessionSend{
				SessionID: sessionID, Role: client.SessionRoleUser, Text: "look", Attachments: testCase.drafts,
			})
			if err == nil {
				t.Fatal("storeMessage() accepted the images, want a refusal")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("storeMessage() error = %v, want a sentence about %q", err, testCase.want)
			}
		})
	}
	if entries, err := os.ReadDir(filepath.Join(f.dir, attachmentDirName)); err == nil && len(entries) != 0 {
		t.Fatalf("the attachment folder holds %d entries after refused sends, want none", len(entries))
	}
	messages, err := f.daemon.sessions.Messages(sessionID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("the transcript holds %d messages after refused sends, want none", len(messages))
	}
}

// TestAFormatIsReadFromTheBytesNotFromTheName pins that only the bytes decide
// the format: a PNG named as text stays a PNG, and text named as a PNG stays
// text. A path in the name is refused, and a truncated GIF header is refused.
func TestAFormatIsReadFromTheBytesNotFromTheName(t *testing.T) {
	f := newAttachmentFixture(t)
	sessionID := f.session(t)
	_, stored, err := decodeAttachment(client.SessionAttachmentDraft{
		Data: base64.StdEncoding.EncodeToString(tinyPNG(t)), Name: "notes.txt",
	})
	if err != nil {
		t.Fatalf("decodeAttachment() error = %v", err)
	}
	if stored.MIMEType != "image/png" || stored.Name != "notes.txt" {
		t.Fatalf("the type of the bytes = %s %q, want image/png notes.txt", stored.MIMEType, stored.Name)
	}
	_, text, err := decodeAttachment(client.SessionAttachmentDraft{
		Data: base64.StdEncoding.EncodeToString([]byte("hello world")), Name: "photo.png",
	})
	if err != nil {
		t.Fatalf("decodeAttachment() error = %v, want text accepted", err)
	}
	if text.MIMEType != "text/plain" || text.Name != "photo.png" {
		t.Fatalf("text named as a PNG = %s %q, want text/plain photo.png", text.MIMEType, text.Name)
	}
	if _, _, err := decodeAttachment(client.SessionAttachmentDraft{
		Data: base64.StdEncoding.EncodeToString([]byte("hello")), Name: "../secret.txt",
	}); err == nil || !strings.Contains(err.Error(), "path") {
		t.Fatalf("decodeAttachment() error = %v, want a path refusal", err)
	}
	if _, err := f.daemon.storeMessage(client.SessionSend{
		SessionID: sessionID, Role: client.SessionRoleUser, Text: "look",
		Attachments: []client.SessionAttachmentDraft{draft(append([]byte("GIF89a"), make([]byte, 4)...))},
	}); err == nil {
		t.Fatal("storeMessage() accepted a truncated GIF header, want a refusal")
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
// socket is the only server raised to read a body that large, so a message at
// every limit has to fit inside it and a paired device keeps the small default.
func TestOneSendFitsTheLocalRPCBody(t *testing.T) {
	encoded := base64.StdEncoding.EncodedLen(maxAttachmentTotalBytes)
	if encoded+maxMessageBytes+4096 > localRPCBodyBytes {
		t.Fatalf("a message at every limit takes %d bytes, want at most the %d of a local RPC request", encoded+maxMessageBytes+4096, localRPCBodyBytes)
	}
	if localRPCBodyBytes <= gateway.DefaultMaxBodyBytes {
		t.Fatalf("the local body limit %d, want more than the %d a paired device may post", localRPCBodyBytes, gateway.DefaultMaxBodyBytes)
	}
	if encoded+maxMessageBytes+4096 <= gateway.DefaultMaxBodyBytes {
		t.Fatal("a message at every limit fits the default body, so the local socket would not need the raise")
	}
	// One image read back is base64 of it inside the answer of
	// session.attachment, which has to fit the answer limit of a client.
	if got, want := base64.StdEncoding.EncodedLen(maxAttachmentBytes)+4096, client.MaxResponseBytes; got > want {
		t.Fatalf("one image read back takes %d bytes, want at most the %d an answer may carry", got, want)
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

// TestTheSameImageSentAtOnceIsStoredOncePerSession pins the store under
// parallel sends: the same picture sent many times at once in one session and
// in another leaves one file per session, and every stored message names an
// image whose bytes read back.
func TestTheSameImageSentAtOnceIsStoredOncePerSession(t *testing.T) {
	f := newAttachmentFixture(t)
	first, second := f.session(t), f.session(t)
	sent := tinyPNG(t)

	const senders = 4
	stored := make(chan client.SessionMessage, 2*senders)
	var wg sync.WaitGroup
	for range senders {
		for _, sessionID := range []string{first, second} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				message, err := f.daemon.storeMessage(client.SessionSend{
					SessionID: sessionID, Role: client.SessionRoleUser, Text: "look",
					Attachments: []client.SessionAttachmentDraft{draft(sent)},
				})
				if err != nil {
					t.Errorf("storeMessage() error = %v", err)
					return
				}
				stored <- message
			}()
		}
	}
	wg.Wait()
	close(stored)
	if t.Failed() {
		return
	}
	count := 0
	for message := range stored {
		count++
		attachment, data, err := f.daemon.attachmentData(message.SessionID, message.Attachments[0].ID)
		if err != nil {
			t.Fatalf("attachmentData() error = %v", err)
		}
		if !bytes.Equal(data, sent) || attachment.MIMEType != "image/png" {
			t.Fatalf("the image of message %s = %s of %d bytes, want the %d bytes that were sent", message.ID, attachment.MIMEType, len(data), len(sent))
		}
	}
	if count != 2*senders {
		t.Fatalf("%d messages were stored, want %d", count, 2*senders)
	}
	for _, sessionID := range []string{first, second} {
		entries, err := os.ReadDir(filepath.Join(f.dir, attachmentDirName, sessionID))
		if err != nil {
			t.Fatalf("ReadDir() error = %v", err)
		}
		if len(entries) != 1 || entries[0].Name() != attachmentID(sent) {
			t.Fatalf("session %s holds %d entries, want the one image the sends stored", sessionID, len(entries))
		}
	}
}

// TestASendThatFailsKeepsTheImageAnotherSendStored pins the hold across
// storing an image and the message naming it: a send of the same picture that
// fails after it stored the file takes back out only what it stored itself, so
// a message another send stored keeps its image.
func TestASendThatFailsKeepsTheImageAnotherSendStored(t *testing.T) {
	f := newAttachmentFixture(t)
	sessionID := f.session(t)
	sent := tinyPNG(t)
	tooLong := strings.Repeat("x", maxMessageBytes+1)

	for range 20 {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := f.daemon.storeMessage(client.SessionSend{
				SessionID: sessionID, Role: client.SessionRoleUser, Text: tooLong,
				Attachments: []client.SessionAttachmentDraft{draft(sent)},
			})
			if err == nil {
				t.Error("storeMessage() accepted text over the limit, want a refusal")
			}
		}()
		go func() {
			defer wg.Done()
			message, err := f.daemon.storeMessage(client.SessionSend{
				SessionID: sessionID, Role: client.SessionRoleUser, Text: "look",
				Attachments: []client.SessionAttachmentDraft{draft(sent)},
			})
			if err != nil {
				t.Errorf("storeMessage() error = %v", err)
				return
			}
			_, data, err := f.daemon.attachmentData(sessionID, message.Attachments[0].ID)
			if err != nil {
				t.Errorf("the image of a stored message is gone after another send failed: %v", err)
				return
			}
			if !bytes.Equal(data, sent) {
				t.Errorf("the image of a stored message = %d bytes, want the %d bytes that were sent", len(data), len(sent))
			}
		}()
		wg.Wait()
	}
	// The transcript of the session holds only the messages that succeeded, and
	// every one of their images is still there.
	messages, err := f.daemon.sessions.Messages(sessionID, 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	if len(messages) != 20 {
		t.Fatalf("the transcript holds %d messages, want the 20 that succeeded", len(messages))
	}
	for _, message := range messages {
		if _, _, err := f.daemon.attachmentData(sessionID, message.Attachments[0].ID); err != nil {
			t.Fatalf("the image of message %s is gone: %v", message.ID, err)
		}
	}
}

// TestDeletingASessionWhileAnotherSendsTheSameImage pins that the folder of a
// session is deleted without touching another session's copy: a deletion and a
// send of the same picture interleaved either way leave the surviving session
// with its image and the deleted session with no folder.
func TestDeletingASessionWhileAnotherSendsTheSameImage(t *testing.T) {
	f := newAttachmentFixture(t)
	kept := f.session(t)
	sent := tinyPNG(t)

	for range 10 {
		// A session of its own per round, so the round before never took the
		// session of this one away.
		doomed := f.session(t)
		f.image(t, doomed, "look", sent)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := f.daemon.sessions.Delete(doomed); err != nil && !errors.Is(err, errSessionNotFound) {
				t.Errorf("sessions.Delete() error = %v", err)
				return
			}
			f.daemon.dropSessionAttachments(doomed)
		}()
		go func() {
			defer wg.Done()
			if _, err := f.daemon.storeMessage(client.SessionSend{
				SessionID: kept, Role: client.SessionRoleUser, Text: "look",
				Attachments: []client.SessionAttachmentDraft{draft(sent)},
			}); err != nil {
				t.Errorf("storeMessage() error = %v", err)
			}
		}()
		wg.Wait()
		doomedDir, err := f.daemon.attachmentSessionDir(doomed)
		if err != nil {
			t.Fatalf("attachmentSessionDir() error = %v", err)
		}
		if _, err := os.Stat(doomedDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the folder of the deleted session = %v, want it gone", err)
		}
		attachment, data, err := f.daemon.attachmentData(kept, attachmentID(sent))
		if err != nil {
			t.Fatalf("the image of the surviving session = %v, want it kept", err)
		}
		if !bytes.Equal(data, sent) || attachment.MIMEType != "image/png" {
			t.Fatalf("the image of the surviving session = %s of %d bytes, want the %d bytes that were sent", attachment.MIMEType, len(data), len(sent))
		}
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// tinyPNG is a 2x1 PNG: small enough for every test, and with a size that is
// not a square so a swapped width and height shows.
func tinyPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	picture.Set(0, 0, color.NRGBA{R: 0xff, A: 0xff})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatalf("build a PNG: %v", err)
	}
	return buffer.Bytes()
}

// pngHeaderOnly is the header of a PNG that claims the size it is given and
// holds no pixels. It is how a decompression bomb looks from the outside.
func pngHeaderOnly(t *testing.T, width, height uint32) []byte {
	t.Helper()
	header := make([]byte, 13)
	binary.BigEndian.PutUint32(header[0:4], width)
	binary.BigEndian.PutUint32(header[4:8], height)
	header[8], header[9] = 8, 2
	chunk := append([]byte("IHDR"), header...)
	var buffer bytes.Buffer
	buffer.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	_ = binary.Write(&buffer, binary.BigEndian, uint32(len(header)))
	buffer.Write(chunk)
	_ = binary.Write(&buffer, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return buffer.Bytes()
}

// webpHeader is a WebP file of the given layout and size, with no image data.
func webpHeader(layout string, width, height uint32) []byte {
	var buffer bytes.Buffer
	buffer.WriteString("RIFF")
	_ = binary.Write(&buffer, binary.LittleEndian, uint32(20))
	buffer.WriteString("WEBP")
	buffer.WriteString(layout)
	_ = binary.Write(&buffer, binary.LittleEndian, uint32(10))
	switch layout {
	case "VP8X":
		buffer.Write(make([]byte, 4))
		buffer.Write([]byte{byte(width - 1), byte((width - 1) >> 8), byte((width - 1) >> 16)})
		buffer.Write([]byte{byte(height - 1), byte((height - 1) >> 8), byte((height - 1) >> 16)})
	case "VP8L":
		buffer.WriteByte(0x2f)
		bits := (width - 1) | (height-1)<<14
		_ = binary.Write(&buffer, binary.LittleEndian, bits)
	case "VP8 ":
		buffer.Write([]byte{0x10, 0x00, 0x00})
		buffer.Write([]byte{0x9d, 0x01, 0x2a})
		buffer.Write([]byte{byte(width), byte((width >> 8) & 0x3f), byte(height), byte((height >> 8) & 0x3f)})
	}
	return buffer.Bytes()
}

// startAttachmentDaemon starts a daemon over a data directory of the test's
// choosing, so a test can reopen the same directory.
func startAttachmentDaemon(t *testing.T, dir string, mutate func(*Config)) *testDaemon {
	t.Helper()
	return startTestDaemon(t, func(cfg *Config) {
		cfg.DataDir = dir
		if mutate != nil {
			mutate(cfg)
		}
	})
}

// draft makes one image draft of the wire shape a caller sends.
func draft(data []byte) client.SessionAttachmentDraft {
	return client.SessionAttachmentDraft{Data: base64.StdEncoding.EncodeToString(data)}
}

// caller is the Call of a local or a remote client.
type caller interface {
	Call(context.Context, string, any) (json.RawMessage, error)
}

// callOn sends one request on any client and decodes its result.
func callOn(t *testing.T, c caller, method string, params, out any) {
	t.Helper()
	raw, err := c.Call(testContext(t), method, params)
	if err != nil {
		t.Fatalf("%s error = %v", method, err)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decode %s: %v (%s)", method, err, raw)
	}
}

// newSession creates one session in a project of the daemon.
func newSession(t *testing.T, c caller, agent string) client.Session {
	t.Helper()
	var project client.Project
	callOn(t, c, client.MethodProjectRegister, map[string]string{"name": "Studio", "rootPath": t.TempDir()}, &project)
	params := map[string]any{"projectId": project.ID, "title": "Studio"}
	if agent != "" {
		params["agent"] = agent
	}
	var session client.Session
	callOn(t, c, client.MethodSessionCreate, params, &session)
	return session
}

// TestAnImageReachesTheTestAgent is the main line: an image sent with a message
// reaches the agent process as an ACP image block, with the type the daemon read
// from the bytes and the bytes the caller handed over.
func TestAnImageReachesTheTestAgent(t *testing.T) {
	d := startAgentDaemon(t)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]any{"projectId": d.project.ID, "title": "Roses", "agent": "tester"}, &session)

	sent := tinyPNG(t)
	var message client.SessionMessage
	d.call(client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser, Text: "image",
		Attachments: []client.SessionAttachmentDraft{draft(sent)},
	}, &message)
	if len(message.Attachments) != 1 {
		t.Fatalf("message = %+v, want one image", message)
	}
	attachment := message.Attachments[0]
	if attachment.MIMEType != "image/png" || attachment.Bytes != len(sent) || attachment.Width != 2 || attachment.Height != 1 {
		t.Fatalf("attachment = %+v, want the PNG that was sent", attachment)
	}
	if state := d.rest(session.ID); state.Status != agentsession.StatusIdle {
		t.Fatalf("state = %+v, want the turn to finish", state)
	}
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": session.ID}, &messages)
	if len(messages) != 2 {
		t.Fatalf("transcript = %+v, want the message and the reply", messages)
	}
	if want := fmt.Sprintf("image/png %d bytes", len(sent)); strings.TrimSpace(messages[1].Text) != want {
		t.Fatalf("the agent read %q, want %q", messages[1].Text, want)
	}
}

// TestAMessageOfImagesAloneReachesTheTestAgent pins that a message may be
// images alone: no text goes with it and the image still reaches the agent.
func TestAMessageOfImagesAloneReachesTheTestAgent(t *testing.T) {
	d := startAgentDaemon(t)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]any{"projectId": d.project.ID, "title": "Roses", "agent": "tester"}, &session)

	sent := tinyPNG(t)
	var message client.SessionMessage
	d.call(client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser,
		Attachments: []client.SessionAttachmentDraft{draft(sent)},
	}, &message)
	if message.Text != "" || len(message.Attachments) != 1 {
		t.Fatalf("message = %+v, want images alone", message)
	}
	if state := d.rest(session.ID); state.Status != agentsession.StatusIdle {
		t.Fatalf("state = %+v, want the turn to finish", state)
	}
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": session.ID}, &messages)
	if len(messages) != 2 {
		t.Fatalf("transcript = %+v, want the message and the reply", messages)
	}
	if want := fmt.Sprintf("image/png %d bytes", len(sent)); strings.TrimSpace(messages[1].Text) != want {
		t.Fatalf("the agent read %q, want %q", messages[1].Text, want)
	}
}

// TestAnImageOverTheLimitsIsRefused pins what a send refuses, with a sentence
// that says which limit it went over. Nothing of a refused message is stored.
func TestAnImageOverTheLimitsIsRefused(t *testing.T) {
	started := startTestDaemon(t, nil)
	session := newSession(t, started.client, "")
	big := make([]byte, maxAttachmentBytes+1)
	copy(big, tinyPNG(t))
	cases := []struct {
		name   string
		drafts []client.SessionAttachmentDraft
		want   string
	}{
		{name: "too large", drafts: []client.SessionAttachmentDraft{draft(big)}, want: "384 KB"},
		{
			name: "too many",
			drafts: []client.SessionAttachmentDraft{
				draft(tinyPNG(t)), draft(tinyPNG(t)), draft(tinyPNG(t)), draft(tinyPNG(t)), draft(tinyPNG(t)),
			},
			want: "at most 4 images",
		},
		{
			name:   "not an image",
			drafts: []client.SessionAttachmentDraft{draft([]byte("this is a text file that says it is a png"))},
			want:   "only PNG, JPEG, GIF and WebP images are accepted",
		},
		{
			name:   "not base64",
			drafts: []client.SessionAttachmentDraft{{Data: "not base64!"}},
			want:   "not valid base64",
		},
		{
			name:   "empty",
			drafts: []client.SessionAttachmentDraft{{Data: ""}},
			want:   "empty",
		},
		{
			name:   "enormous",
			drafts: []client.SessionAttachmentDraft{draft(pngHeaderOnly(t, 20000, 20000))},
			want:   "pixels",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := started.client.Call(testContext(t), client.MethodSessionSend, client.SessionSend{
				SessionID: session.ID, Role: client.SessionRoleUser, Text: "look", Attachments: testCase.drafts,
			})
			if err == nil {
				t.Fatal("session.send accepted the images, want a refusal")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("session.send error = %v, want a sentence about %q", err, testCase.want)
			}
		})
	}
	var messages []client.SessionMessage
	call(t, started, client.MethodSessionMessages, map[string]string{"sessionId": session.ID}, &messages)
	if len(messages) != 0 {
		t.Fatalf("transcript = %+v, want nothing stored for a refused send", messages)
	}
}

// TestTheImagesOfOneMessageAreBoundedTogether pins the total limit: four images
// that are each under the per image limit are refused once they add up to more
// than a message may carry.
func TestTheImagesOfOneMessageAreBoundedTogether(t *testing.T) {
	started := startTestDaemon(t, nil)
	session := newSession(t, started.client, "")
	// Four different images of 150 KiB each: under the per image limit, over the
	// total one.
	drafts := make([]client.SessionAttachmentDraft, 0, maxAttachmentsPerMessage)
	for i := range maxAttachmentsPerMessage {
		filler := bytes.Repeat([]byte{byte(i)}, 150<<10)
		drafts = append(drafts, draft(append(tinyPNG(t), filler...)))
	}
	_, err := started.client.Call(testContext(t), client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser, Text: "look", Attachments: drafts,
	})
	if err == nil || !strings.Contains(err.Error(), "take at most 512 KB") {
		t.Fatalf("session.send error = %v, want the total limit", err)
	}
}

// TestTheImagesOfAMessageAreReadBack pins session.attachment: the images of a
// message come back with the type and the bytes they were stored with.
func TestTheImagesOfAMessageAreReadBack(t *testing.T) {
	started := startTestDaemon(t, nil)
	session := newSession(t, started.client, "")
	sent := tinyPNG(t)
	var message client.SessionMessage
	call(t, started, client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser, Text: "look",
		Attachments: []client.SessionAttachmentDraft{draft(sent)},
	}, &message)

	var got client.SessionAttachmentData
	call(t, started, client.MethodSessionAttachment, map[string]string{
		"sessionId": session.ID, "attachmentId": message.Attachments[0].ID,
	}, &got)
	raw, err := base64.StdEncoding.DecodeString(got.Data)
	if err != nil {
		t.Fatalf("decode the image: %v", err)
	}
	if !bytes.Equal(raw, sent) {
		t.Fatalf("session.attachment returned %d bytes, want the %d bytes that were sent", len(raw), len(sent))
	}
	if got.Attachment.MIMEType != "image/png" || got.SessionID != session.ID {
		t.Fatalf("session.attachment = %+v", got)
	}

	// The stored file carries the permissions of the data directory rule.
	path, err := started.daemon.attachmentPath(message.Attachments[0].ID)
	if err != nil {
		t.Fatalf("attachmentPath() error = %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%q) error = %v", path, err)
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
}

// TestAnImageOfAnotherSessionIsRefused pins that an id is only good inside the
// session that holds it, so no caller can read the images of another session or
// name a file outside the attachment folder.
func TestAnImageOfAnotherSessionIsRefused(t *testing.T) {
	started := startTestDaemon(t, nil)
	first := newSession(t, started.client, "")
	second := newSession(t, started.client, "")
	var message client.SessionMessage
	call(t, started, client.MethodSessionSend, client.SessionSend{
		SessionID: first.ID, Role: client.SessionRoleUser, Text: "look",
		Attachments: []client.SessionAttachmentDraft{draft(tinyPNG(t))},
	}, &message)
	id := message.Attachments[0].ID

	for _, params := range []map[string]string{
		{"sessionId": second.ID, "attachmentId": id},
		{"sessionId": first.ID, "attachmentId": "../../sessions.json"},
		{"sessionId": first.ID, "attachmentId": id + "/../" + id},
	} {
		if _, err := started.client.Call(testContext(t), client.MethodSessionAttachment, params); err == nil {
			t.Fatalf("session.attachment accepted %v, want a refusal", params)
		}
	}
}

// TestImagesSurviveARestart pins that the images of a transcript are read again
// after the daemon starts over the same data directory, which is what a user
// reopening the app does.
func TestImagesSurviveARestartOverTheDaemon(t *testing.T) {
	dir := t.TempDir()
	started := startAttachmentDaemon(t, dir, nil)
	session := newSession(t, started.client, "")
	sent := tinyPNG(t)
	var message client.SessionMessage
	call(t, started, client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser, Text: "look",
		Attachments: []client.SessionAttachmentDraft{draft(sent)},
	}, &message)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := started.daemon.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	reopened := startAttachmentDaemon(t, dir, nil)
	var messages []client.SessionMessage
	call(t, reopened, client.MethodSessionMessages, map[string]string{"sessionId": session.ID}, &messages)
	if len(messages) != 1 || len(messages[0].Attachments) != 1 {
		t.Fatalf("transcript after the restart = %+v", messages)
	}
	var got client.SessionAttachmentData
	call(t, reopened, client.MethodSessionAttachment, map[string]string{
		"sessionId": session.ID, "attachmentId": messages[0].Attachments[0].ID,
	}, &got)
	raw, err := base64.StdEncoding.DecodeString(got.Data)
	if err != nil || !bytes.Equal(raw, sent) {
		t.Fatalf("the image after the restart = %d bytes (err %v), want the %d bytes that were sent", len(raw), err, len(sent))
	}
}

// TestAnAgentThatDeclaresNoImagesFailsTheMessage is the second half of the rule
// for an agent that takes no images: the first message reaches it, its handshake
// says no, and the next message with an image is refused before it is stored. A
// message that was stored anyway fails its turn with a sentence about images
// instead of reaching the agent without them.
func TestAnAgentThatDeclaresNoImagesFailsTheMessage(t *testing.T) {
	t.Setenv(agenttest.EnvNoImages, "1")
	d := startAgentDaemon(t)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]any{"projectId": d.project.ID, "title": "Roses", "agent": "tester"}, &session)

	// The first message has no image: it only teaches the daemon what the agent
	// declared.
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "echo words"}, nil)
	if state := d.rest(session.ID); state.Status != agentsession.StatusIdle {
		t.Fatalf("state = %+v, want the first turn to finish", state)
	}
	if supported, known := d.daemon.agents.ImagesSupported(session.ID); !known || supported {
		t.Fatalf("ImagesSupported() = (%t, %t), want a known no", supported, known)
	}

	_, err := d.client.Call(testContext(t), client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser, Text: "look",
		Attachments: []client.SessionAttachmentDraft{draft(tinyPNG(t))},
	})
	if err == nil || !strings.Contains(err.Error(), "does not accept images") {
		t.Fatalf("session.send error = %v, want a refusal before the message is stored", err)
	}
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": session.ID}, &messages)
	if len(messages) != 2 {
		t.Fatalf("transcript = %+v, want the refused message to be no message at all", messages)
	}
}

// TestAnImageForAnAgentThatTakesNoneFailsTheTurn pins the other half: when the
// daemon did not know yet, the message is stored, and its turn fails with a
// sentence about images. The image is never dropped on the way.
func TestAnImageForAnAgentThatTakesNoneFailsTheTurn(t *testing.T) {
	t.Setenv(agenttest.EnvNoImages, "1")
	d := startAgentDaemon(t)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]any{"projectId": d.project.ID, "title": "Roses", "agent": "tester"}, &session)

	d.call(client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser, Text: "image",
		Attachments: []client.SessionAttachmentDraft{draft(tinyPNG(t))},
	}, nil)
	state := d.rest(session.ID)
	if state.Status != agentsession.StatusFailed || !strings.Contains(state.Error, "does not accept images") {
		t.Fatalf("state = %+v, want a failed turn that says the agent takes no images", state)
	}
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": session.ID}, &messages)
	if len(messages) != 1 || len(messages[0].Attachments) != 1 {
		t.Fatalf("transcript = %+v, want the message with its image kept", messages)
	}
}

// TestAPairedDeviceReadsTheTranscriptButNotItsImages pins that the images of a
// transcript stay on the local socket: a phone still reads the conversation and
// sees that a message carries an image, and asking for the bytes of that image
// is refused.
func TestAPairedDeviceReadsTheTranscriptButNotItsImages(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)
	session := newSession(t, h.local, "")
	var message client.SessionMessage
	callOn(t, h.local, client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser, Text: "look",
		Attachments: []client.SessionAttachmentDraft{draft(tinyPNG(t))},
	}, &message)
	_, remote := h.pair("phone")

	var messages []client.SessionMessage
	raw, err := remote.Call(ctx, client.MethodSessionMessages, map[string]string{"sessionId": session.ID})
	if err != nil {
		t.Fatalf("session.messages over the remote gateway error = %v", err)
	}
	if err := json.Unmarshal(raw, &messages); err != nil {
		t.Fatalf("decode session.messages: %v", err)
	}
	if len(messages) != 1 || len(messages[0].Attachments) != 1 {
		t.Fatalf("transcript over the remote gateway = %+v, want the message with its image", messages)
	}
	if _, err := remote.Call(ctx, client.MethodSessionAttachment, map[string]string{
		"sessionId": session.ID, "attachmentId": messages[0].Attachments[0].ID,
	}); err == nil {
		t.Fatal("session.attachment was served to a paired device, want the local socket alone")
	}
}

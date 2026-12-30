package daemonlink_test

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
)

// TestSendWithAttachmentsCarriesNamesAndTypes runs a real honeycombd, sends a
// message that carries one file and no text, and reads back its name, type and
// bytes.
func TestSendWithAttachmentsCarriesNamesAndTypes(t *testing.T) {
	daemon := daemontest.Start(t)
	link := dial(t, daemon.Socket)
	_, session := seed(t, link, t.TempDir())

	content := "# Notes\n\nSome words."
	draft := daemonlink.SessionAttachmentDraft{
		Data:     base64.StdEncoding.EncodeToString([]byte(content)),
		Name:     "notes.md",
		MIMEType: "text/markdown",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	message, err := link.SendWithAttachments(ctx, session.ID, "", []daemonlink.SessionAttachmentDraft{draft})
	if err != nil {
		t.Fatalf("SendWithAttachments: %v", err)
	}
	if message.Text != "" {
		t.Errorf("the message of one file carries the text %q", message.Text)
	}
	if len(message.Attachments) != 1 {
		t.Fatalf("the sent message carries %d attachments, want 1", len(message.Attachments))
	}
	sent := message.Attachments[0]
	if sent.Name != "notes.md" || sent.MIMEType != "text/markdown" || sent.Bytes != len(content) {
		t.Errorf("the stored attachment is %+v, want notes.md as text/markdown with %d bytes", sent, len(content))
	}

	messages, err := link.Messages(ctx, session.ID)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	last := messages[len(messages)-1]
	if last.Text != "" || len(last.Attachments) != 1 {
		t.Fatalf("the last message is %+v, want the file alone", last)
	}
	if last.Attachments[0].Name != "notes.md" || last.Attachments[0].MIMEType != "text/markdown" {
		t.Errorf("the transcript attachment is %+v, want notes.md as text/markdown", last.Attachments[0])
	}
	converted := daemonlink.Message(last)
	if len(converted.Attachments) != 1 {
		t.Fatalf("the converted message carries %d attachments, want 1", len(converted.Attachments))
	}
	if converted.Attachments[0].Name != "notes.md" || converted.Attachments[0].MIMEType != "text/markdown" {
		t.Errorf("the converted attachment is %+v, want notes.md as text/markdown", converted.Attachments[0])
	}

	data, attachment, err := link.Attachment(ctx, session.ID, sent.ID)
	if err != nil {
		t.Fatalf("Attachment: %v", err)
	}
	if attachment.Name != "notes.md" || string(data) != content {
		t.Errorf("the read back attachment is %+v with %q, want notes.md with %q", attachment, data, content)
	}
}

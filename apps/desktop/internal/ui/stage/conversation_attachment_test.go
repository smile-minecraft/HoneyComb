package stage

import (
	"testing"
	"time"
)

// TestConversationKeepsAttachmentNamesAndTypes proves a message that carries
// images and files keeps the name and type of each of them in the transcript,
// and that a message of attachments alone is a message.
func TestConversationKeepsAttachmentNamesAndTypes(t *testing.T) {
	view := NewConversationView()
	view.AppendMessage(BotMessage{
		ID:        "msg-files",
		SessionID: "session-1",
		Author:    "You",
		FromUser:  true,
		Timestamp: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC),
		Attachments: []MessageImage{
			{ID: "image-1", Name: "shot.png", MIMEType: "image/png", Bytes: 1200, Width: 40, Height: 20},
			{ID: "file-1", Name: "notes.md", MIMEType: "text/markdown", Bytes: 2048},
		},
	})
	messages := view.Messages()
	if len(messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(messages))
	}
	message := messages[0]
	if message.Text != "" {
		t.Errorf("a message of attachments alone carries the text %q", message.Text)
	}
	if len(message.Attachments) != 2 {
		t.Fatalf("attachments = %d, want 2", len(message.Attachments))
	}
	if message.Attachments[0].Name != "shot.png" || message.Attachments[0].MIMEType != "image/png" {
		t.Errorf("the image is %+v, want shot.png as image/png", message.Attachments[0])
	}
	if message.Attachments[1].Name != "notes.md" || message.Attachments[1].MIMEType != "text/markdown" || message.Attachments[1].Bytes != 2048 {
		t.Errorf("the file is %+v, want notes.md as text/markdown with 2048 bytes", message.Attachments[1])
	}
}

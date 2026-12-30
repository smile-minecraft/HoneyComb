package client

import (
	"encoding/json"
	"testing"
)

// TestAnOldImageDraftStillDecodes pins that a caller which sends only the
// base64 of an image keeps working after name and a MIME hint were added.
func TestAnOldImageDraftStillDecodes(t *testing.T) {
	var draft SessionAttachmentDraft
	if err := json.Unmarshal([]byte(`{"data":"aGVsbG8="}`), &draft); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if draft.Data != "aGVsbG8=" || draft.Name != "" || draft.MIMEType != "" {
		t.Fatalf("draft = %+v, want data alone", draft)
	}

	var stored SessionAttachment
	if err := json.Unmarshal([]byte(`{"id":"abc","mimeType":"image/png","bytes":1,"width":2,"height":3}`), &stored); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if stored.ID != "abc" || stored.Name != "" || stored.MIMEType != "image/png" || stored.Width != 2 {
		t.Fatalf("attachment = %+v, want an unnamed image", stored)
	}

	named := SessionAttachmentDraft{Data: "aGVsbG8=", Name: "notes.md", MIMEType: "text/markdown"}
	raw, err := json.Marshal(named)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	var again SessionAttachmentDraft
	if err := json.Unmarshal(raw, &again); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if again != named {
		t.Fatalf("round trip = %+v, want %+v", again, named)
	}
}

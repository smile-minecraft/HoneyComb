package agentsession

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// testPNG is a small PNG with a size that is not a square, so a swapped width
// and height shows.
func testPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	picture.Set(0, 0, color.NRGBA{G: 0xff, A: 0xff})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatalf("build a PNG: %v", err)
	}
	return buffer.Bytes()
}

// sendImages stores and delivers one user message with images, the way the
// daemon does: the transcript names the images and the store holds their bytes.
func (b *bench) sendImages(id, text string, images ...Attachment) orchestrator.AgentDelivery {
	b.t.Helper()
	refs := make([]orchestrator.SessionAttachment, 0, len(images))
	for _, image := range images {
		b.store.storeAttachment(id, image)
		refs = append(refs, orchestrator.SessionAttachment{ID: image.ID, MIMEType: image.MIMEType, Name: image.Name})
	}
	promptID := b.store.add(id, "user", text)
	delivery, err := b.m.Deliver(WithPromptID(b.t.Context(), promptID), orchestrator.SessionMessage{
		SessionID: id, Text: text, Attachments: refs,
	})
	if err != nil {
		b.t.Fatalf("Deliver(%q): %v", text, err)
	}
	return delivery
}

// TestAnImageReachesTheAgentProcess is the main line of an attachment: a
// message with an image is delivered to a real agent process, which answers
// with the type and the size of the image it received.
func TestAnImageReachesTheAgentProcess(t *testing.T) {
	b := newBench(t, nil)
	sent := testPNG(t)
	if delivery := b.sendImages("s1", "image", Attachment{ID: "img-1", MIMEType: "image/png", Data: sent}); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery = %+v, want the message queued", delivery)
	}
	if state := b.rest("s1"); state.Status != StatusIdle {
		t.Fatalf("state = %+v, want the turn to finish", state)
	}
	replies := b.store.replies("s1")
	if len(replies) != 1 {
		t.Fatalf("replies = %q, want one answer", replies)
	}
	if want := "image/png " + strconv.Itoa(len(sent)) + " bytes"; strings.TrimSpace(replies[0]) != want {
		t.Fatalf("the agent received %q, want %q", replies[0], want)
	}
}

// TestAMessageOfImagesAloneReachesTheAgentProcess pins that a message may carry
// images and no text at all.
func TestAMessageOfImagesAloneReachesTheAgentProcess(t *testing.T) {
	b := newBench(t, nil)
	sent := testPNG(t)
	if delivery := b.sendImages("s1", "", Attachment{ID: "img-1", MIMEType: "image/png", Data: sent}); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery = %+v, want the message queued", delivery)
	}
	if state := b.rest("s1"); state.Status != StatusIdle {
		t.Fatalf("state = %+v, want the turn to finish", state)
	}
	replies := b.store.replies("s1")
	if len(replies) != 1 || strings.TrimSpace(replies[0]) != "image/png "+strconv.Itoa(len(sent))+" bytes" {
		t.Fatalf("replies = %q, want the agent to report the image it received", replies)
	}
}

// TestImagesWaitInTheQueue pins that an image of a message that waited its turn
// still reaches the agent: the message names the image and its bytes are read
// when the turn starts.
func TestImagesWaitInTheQueue(t *testing.T) {
	b := newBench(t, nil)
	sent := testPNG(t)
	if delivery := b.send("s1", "sleep"); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery = %+v", delivery)
	}
	if delivery := b.sendImages("s1", "image", Attachment{ID: "img-1", MIMEType: "image/png", Data: sent}); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery of the queued image = %+v, want it queued behind the running turn", delivery)
	}
	b.rest("s1")
	replies := b.store.replies("s1")
	if len(replies) < 2 {
		t.Fatalf("replies = %q, want the answer of the queued message", replies)
	}
	if want := "image/png " + strconv.Itoa(len(sent)) + " bytes"; strings.TrimSpace(replies[len(replies)-1]) != want {
		t.Fatalf("the agent received %q, want %q", replies[len(replies)-1], want)
	}
}

// TestAnAgentThatTakesNoImagesFailsTheTurn pins that an image is never dropped
// on the way: an agent that declared no image support fails the turn with a
// sentence about images instead of reaching its model without them.
func TestAnAgentThatTakesNoImagesFailsTheTurn(t *testing.T) {
	t.Setenv(agenttest.EnvNoImages, "1")
	b := newBench(t, nil)
	if delivery := b.sendImages("s1", "image", Attachment{ID: "img-1", MIMEType: "image/png", Data: testPNG(t)}); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery = %+v, want the message queued", delivery)
	}
	state := b.rest("s1")
	if state.Status != StatusFailed || !strings.Contains(state.Error, "does not accept images") {
		t.Fatalf("state = %+v, want a failed turn that says the agent takes no images", state)
	}
	if supported, known := b.m.ImagesSupported("s1"); !known || supported {
		t.Fatalf("ImagesSupported() = (%t, %t), want a known no", supported, known)
	}
	if replies := b.store.replies("s1"); len(replies) != 0 {
		t.Fatalf("replies = %q, want the image to reach no agent", replies)
	}
}

// TestAnImageThatIsGoneFailsTheTurn pins what happens when the stored image of a
// message can not be read: the turn fails instead of reaching the agent without
// the image.
func TestAnImageThatIsGoneFailsTheTurn(t *testing.T) {
	b := newBench(t, nil)
	promptID := b.store.add("s1", "user", "image")
	delivery, err := b.m.Deliver(WithPromptID(t.Context(), promptID), orchestrator.SessionMessage{
		SessionID: "s1", Text: "image",
		Attachments: []orchestrator.SessionAttachment{{ID: "img-gone", MIMEType: "image/png"}},
	})
	if err != nil || delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("Deliver() = (%+v, %v), want the message queued", delivery, err)
	}
	state := b.rest("s1")
	if state.Status != StatusFailed || !strings.Contains(state.Error, "image") {
		t.Fatalf("state = %+v, want a failed turn about the image", state)
	}
}

// TestTheHandoffBriefKeepsTheImagesOfEarlierMessages pins that a conversation
// rebuilt in a new agent process is told which earlier messages carried images:
// the images are not sent again, and the brief says they were there.
func TestTheHandoffBriefKeepsTheImagesOfEarlierMessages(t *testing.T) {
	b := newBench(t, nil)
	sent := testPNG(t)
	b.store.mu.Lock()
	b.store.messages["s1"] = []Message{
		{ID: "msg-1", Role: "user", Text: "look at this", Images: 1},
		{ID: "msg-2", Role: "user", Images: 2},
	}
	b.store.mu.Unlock()
	if delivery := b.sendImages("s1", "image", Attachment{ID: "img-1", MIMEType: "image/png", Data: sent}); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery = %+v", delivery)
	}
	if state := b.rest("s1"); state.Status != StatusIdle {
		t.Fatalf("state = %+v", state)
	}
	// The agent opens a fresh conversation, so the daemon hands it the brief of
	// the earlier messages.
	prompts := b.prompts()
	if len(prompts) == 0 {
		t.Fatal("the agent received no prompt")
	}
	last := prompts[len(prompts)-1]
	if !strings.Contains(last, "look at this (1 image attached)") {
		t.Fatalf("the brief does not note the image of an earlier message:\n%s", last)
	}
	if !strings.Contains(last, "(2 images attached)") {
		t.Fatalf("the brief lost the message of images alone:\n%s", last)
	}
}

// TestATextAttachmentReachesThePromptWithItsName pins that a UTF-8 file is
// delivered with its name and its body when the agent has no embedded context.
func TestATextAttachmentReachesThePromptWithItsName(t *testing.T) {
	b := newBench(t, nil)
	body := []byte("# notes\n")
	if delivery := b.sendImages("s1", "read this", Attachment{
		ID: "note-1", Name: "notes.md", MIMEType: "text/markdown", Kind: "text", Data: body,
	}); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery = %+v", delivery)
	}
	if state := b.rest("s1"); state.Status != StatusIdle {
		t.Fatalf("state = %+v, want the turn to finish", state)
	}
	prompts := b.prompts()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "notes.md") || !strings.Contains(prompts[0], "# notes") {
		t.Fatalf("prompts = %q, want the file name and its body", prompts)
	}
}

// TestABinaryAttachmentReachesThePromptAsAPath pins that a document the agent
// cannot embed is described by its name, type and daemon-owned path.
func TestABinaryAttachmentReachesThePromptAsAPath(t *testing.T) {
	b := newBench(t, nil)
	const path = "/data/attachments/s1/report"
	if delivery := b.sendImages("s1", "open this", Attachment{
		ID: "pdf-1", Name: "report.pdf", MIMEType: "application/pdf", Kind: "binary",
		Data: []byte("%PDF-1.4\n"), Path: path,
	}); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery = %+v", delivery)
	}
	if state := b.rest("s1"); state.Status != StatusIdle {
		t.Fatalf("state = %+v, want the turn to finish", state)
	}
	prompts := b.prompts()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "report.pdf") || !strings.Contains(prompts[0], path) {
		t.Fatalf("prompts = %q, want the file name and its path", prompts)
	}
}

// TestTheHandoffBriefNamesEarlierFiles pins that a rebuilt conversation lists
// the file names of earlier messages.
func TestTheHandoffBriefNamesEarlierFiles(t *testing.T) {
	b := newBench(t, nil)
	b.store.mu.Lock()
	b.store.messages["s1"] = []Message{
		{ID: "msg-1", Role: "user", Text: "read these", Files: []string{"notes.md", "report.pdf"}},
	}
	b.store.mu.Unlock()
	if delivery := b.sendImages("s1", "go on", Attachment{ID: "img-1", MIMEType: "image/png", Data: testPNG(t)}); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery = %+v", delivery)
	}
	if state := b.rest("s1"); state.Status != StatusIdle {
		t.Fatalf("state = %+v", state)
	}
	prompts := b.prompts()
	if len(prompts) == 0 || !strings.Contains(prompts[len(prompts)-1], "2 attachments: notes.md, report.pdf") {
		t.Fatalf("the brief does not name the earlier files:\n%s", prompts)
	}
}

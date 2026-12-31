package studio

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// testImage makes the bytes of a PNG of the given size.
func testImage(t *testing.T, width, height int) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			picture.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 60, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, picture); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return out.Bytes()
}

// testImageFile writes a PNG the size of the picture to a file and answers its
// path, the way a drop and the file dialog hand one over.
func testImageFile(t *testing.T, name string, width, height int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, testImage(t, width, height), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
	return path
}

// testTextFile writes a text file and answers its path.
func testTextFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
	return path
}

// testZip makes the bytes of a zip holding the given entry names.
func testZip(t *testing.T, names ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for _, name := range names {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("zip.Create(%s): %v", name, err)
		}
		if _, err := entry.Write([]byte("entry")); err != nil {
			t.Fatalf("zip write(%s): %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return out.Bytes()
}

// composerImages answers the attachments the composer of the open conversation
// holds, ready or still being prepared.
func composerImages(model *Model) []composerImage {
	return model.composerImagesOf(model.composerSession())
}

// composerArea answers the middle of the composer, where files are dropped and
// images land.
func composerArea(t *testing.T, tt *ui.Tester) ui.Point {
	t.Helper()
	box, ok := tt.Find("Conversation composer")
	if !ok {
		t.Fatalf("the composer is not in the window (texts %q)", tt.Texts())
	}
	return ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2}
}

// TestAttachmentComposerTakesImagesFromTheDialogTheDropAndAPaste proves the
// three ways an image reaches the composer, and that the button of one takes it
// out again.
func TestAttachmentComposerTakesImagesFromTheDialogTheDropAndAPaste(t *testing.T) {
	model, tt := conversationWindow(t)
	picked := testImageFile(t, "picked.png", 8, 8)
	model.pickAttachmentFiles = func() ([]string, error) { return []string{picked}, nil }

	click(t, tt, "Attach images")
	waitUntil(t, tt, 5*time.Second, func() bool {
		held := composerImages(model)
		return len(held) == 1 && !held[0].Preparing
	}, "the picked image reaches the composer")
	if got := composerImages(model)[0].Name; got != "picked.png" {
		t.Errorf("the picked image is named %q, want the file's name", got)
	}
	if !tt.HasText("Attached files") {
		t.Errorf("the composer does not show the attachments it holds (texts %q)", tt.Texts())
	}

	// A file dragged over the composer says where it will land, and lands.
	dropped := testImageFile(t, "dropped.png", 9, 7)
	at := composerArea(t, tt)
	tt.DragFiles(at)
	tt.Frame()
	if !tt.HasText("Drop files to attach them") {
		t.Errorf("dragging files over the composer showed no hint (texts %q)", tt.Texts())
	}
	tt.DropFiles(at, dropped)
	waitUntil(t, tt, 5*time.Second, func() bool {
		held := composerImages(model)
		return len(held) == 2 && !held[1].Preparing
	}, "the dropped image reaches the composer")

	// A pasted image attaches itself, and the paste is not left as text.
	pasted := testImage(t, 10, 6)
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pasted))))
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Command("paste")
	waitUntil(t, tt, 5*time.Second, func() bool {
		held := composerImages(model)
		return len(held) == 3 && !held[2].Preparing
	}, "the pasted image reaches the composer")
	tt.Frame()
	if draft := model.composerDraft.Peek(); draft != "" {
		t.Errorf("a pasted image left the text %q in the composer", draft)
	}

	// The button beside each attachment takes that one out, and the others
	// stay.
	click(t, tt, "Remove attachment 2 of 3")
	tt.Frame()
	if len(composerImages(model)) != 2 {
		t.Fatalf("attachments after removing one = %d, want 2", len(composerImages(model)))
	}
	if got := composerImages(model)[1].Name; got != "Pasted image" {
		t.Errorf("removing the middle image kept %q second, want the pasted one", got)
	}
}

// TestAttachmentPastedTextStaysText proves a paste of text is the paste of text
// it always was: no attachment is taken, and the text lands in the field.
func TestAttachmentPastedTextStaysText(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.SetClipboardData(transfer.TextData("paste this line"))
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Command("paste")
	tt.Frame()
	if len(composerImages(model)) != 0 {
		t.Errorf("a paste of text attached %d files", len(composerImages(model)))
	}
	if got := model.composerDraft.Peek(); got != "paste this line" {
		t.Errorf("composer draft after a paste of text = %q", got)
	}
}

// TestAttachmentAFileThatIsNotAnImageIsRefused proves a file named like a
// picture is read for what it holds, and that the sentence says why it stayed
// out.
func TestAttachmentAFileThatIsNotAnImageIsRefused(t *testing.T) {
	model, tt := conversationWindow(t)
	path := testTextFile(t, "shot.png", "this is not a picture")
	tt.DropFiles(composerArea(t, tt), path)
	waitUntil(t, tt, 5*time.Second, func() bool { return model.composerNotice.Peek() != "" },
		"the refused file says why")
	tt.Frame()
	if len(composerImages(model)) != 0 {
		t.Errorf("a text file named like a picture was attached")
	}
	if !tt.HasText("Only PNG, JPEG, GIF and WebP images can be attached.") {
		t.Errorf("the composer does not say why the file stayed out (texts %q)", tt.Texts())
	}
}

// TestSendAComposerOfImagesSendsAMessage proves a message may be images alone,
// and that the transcript then holds them.
func TestSendAComposerOfImagesSendsAMessage(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	before := len(model.Shell().Stage().Conversation().Entries())
	model.setComposerImages([]composerImage{{Name: "shot.png", Data: testImage(t, 12, 9)}})
	tt.Frame()
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Key(0, ui.KeyEnter)
	// The demo workspace answers the message it was given, so the send reaches
	// the transcript with the answer that follows it.
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.Shell().Stage().Conversation().Entries()) == before+2
	}, "a message of images alone reaches the transcript")

	entries := model.Shell().Stage().Conversation().Entries()
	message := entries[len(entries)-2].Message
	if len(message.Attachments) != 1 {
		t.Fatalf("the sent message carries %d images, want 1", len(message.Attachments))
	}
	if message.Attachments[0].MIMEType != "image/png" {
		t.Errorf("the image is stored as %q", message.Attachments[0].MIMEType)
	}
	if strings.TrimSpace(message.Text) != "" {
		t.Errorf("a message of images alone carries the text %q", message.Text)
	}
	if len(composerImages(model)) != 0 {
		t.Error("the composer kept the images of the message it sent")
	}
	tt.Frame()
	if !tt.HasText("Attachments of the message") {
		t.Errorf("the transcript does not show the images (texts %q)", tt.Texts())
	}
}

// TestConversationTranscriptShowsAThumbnailThatOpens proves a stored image is
// drawn in the transcript at its ratio, opens at full size, and closes again.
func TestConversationTranscriptShowsAThumbnailThatOpens(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	conversation := model.Shell().Stage().Conversation()
	image := model.keepLocalImage("local-image-1", testImage(t, 40, 20))
	conversation.AppendMessage(stage.BotMessage{
		ID: "with-an-image", SessionID: demoGenUIConversationSession, Author: "You", FromUser: true,
		Timestamp: fixedNow(), Attachments: []stage.MessageImage{image},
	})
	model.refresh()
	tt.Frame()
	if _, ok := tt.Find("Image 1 of 1"); !ok {
		t.Fatalf("the transcript shows no thumbnail (texts %q)", tt.Texts())
	}
	width, height := messageThumbSize(image.Width, image.Height)
	if width != transcriptThumbSide {
		t.Errorf("a wide image takes %v of the %d the box allows", width, transcriptThumbSide)
	}
	if height >= width {
		t.Errorf("the thumbnail of a %dx%d image is %vx%v, so it lost its ratio", image.Width, image.Height, width, height)
	}

	click(t, tt, "Image 1 of 1")
	tt.Frame()
	if got := model.openedImage.Peek(); got != image.ID {
		t.Fatalf("opened image = %q, want %q", got, image.ID)
	}
	if _, ok := tt.Find("Close the image"); !ok {
		t.Fatal("the opened image shows no way to close it")
	}
	click(t, tt, "Close the image")
	tt.Frame()
	if got := model.openedImage.Peek(); got != "" {
		t.Errorf("the image stayed open as %q", got)
	}

	// Escape puts it away too, and the keyboard goes back to the field the
	// message is typed in.
	click(t, tt, "Image 1 of 1")
	tt.Frame()
	if model.openedImage.Peek() == "" {
		t.Fatal("the image did not open again")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if got := model.openedImage.Peek(); got != "" {
		t.Errorf("Escape left the image open as %q", got)
	}
	if !tt.Focused("Message composer") {
		t.Error("Escape did not give the keyboard back to the message field")
	}
}

// TestImageAnImageThatCanNotBeReadSaysSo proves an image the window can not
// read keeps a box of its own with the sentence that explains it, instead of
// an empty space.
func TestImageAnImageThatCanNotBeReadSaysSo(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	conversation := model.Shell().Stage().Conversation()
	conversation.AppendMessage(stage.BotMessage{
		ID: "with-a-lost-image", SessionID: demoGenUIConversationSession, Author: "You", FromUser: true,
		Timestamp: fixedNow(),
		Attachments: []stage.MessageImage{
			{ID: "gone-1", MIMEType: "image/webp", Bytes: 1000, Width: 20, Height: 10},
		},
	})
	model.refresh()
	tt.Frame()
	if !tt.HasText("WebP image. This image is not stored without a daemon.") {
		t.Errorf("the transcript says nothing about the image it lost (texts %q)", tt.Texts())
	}
}

// TestSendAMessageThatDidNotGoOutKeepsItsImages proves a send that fails hands
// the images back to the composer, so a retry sends the same picture again.
func TestSendAMessageThatDidNotGoOutKeepsItsImages(t *testing.T) {
	model, tt := conversationWindow(t)
	picture := testImage(t, 6, 6)
	model.composerDraft.Set("send this again")
	model.restoreDraft("send this again")
	model.restoreImages([][]byte{picture})
	tt.Frame()
	if len(composerImages(model)) != 1 {
		t.Fatalf("images handed back = %d, want 1", len(composerImages(model)))
	}
	if got := model.composerDraft.Peek(); got != "send this again" {
		t.Errorf("the text handed back = %q", got)
	}
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(composerImages(model)) == 1 && composerImages(model)[0].Bitmap != nil
	}, "a handed back image has no preview")
}

// TestAttachmentComposerRefusesMoreThanItCarries proves each limit says so in
// one sentence, and that nothing is taken over it: eight attachments, ten
// megabytes for one file and twenty for a message, as the daemon holds to.
func TestAttachmentComposerRefusesMoreThanItCarries(t *testing.T) {
	model, tt := conversationWindow(t)
	picture := testImage(t, 4, 4)
	tooMany := make([]imageSource, 0, maxComposerAttachments+1)
	for index := 0; index <= maxComposerAttachments; index++ {
		tooMany = append(tooMany, imageSource{Name: fmt.Sprintf("shot-%d.png", index), Data: picture})
	}
	if problem := model.attachImages(tooMany); problem == "" {
		t.Fatal("a message took more attachments than it carries")
	}
	// Nothing of a batch over the limit is taken: a message either fits whole
	// or says why it does not.
	if len(composerImages(model)) != 0 {
		t.Errorf("attachments kept = %d, want none of a batch over the limit", len(composerImages(model)))
	}

	model.setComposerImages(nil)

	// A file far over every limit is refused from its size alone, before it is
	// read: the composer does not swallow a file that is not a picture at all.
	huge := filepath.Join(t.TempDir(), "huge.png")
	if err := os.WriteFile(huge, make([]byte, maxComposerSourceBytes+1), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", huge, err)
	}
	if _, problem := prepareImage(imageSource{Name: "huge.png", Path: huge}); !strings.Contains(problem, "at most") {
		t.Errorf("a file over the source limit says %q", problem)
	}

	// A GIF over the side the composer sends can not be shrunk here, and says
	// so in one sentence instead of being taken and shown broken.
	wide := gifBytes(t, maxComposerImageSide+64, 2)
	if _, problem := prepareImage(imageSource{Name: "wide.gif", Data: wide}); !strings.Contains(problem, "can not shrink a GIF") {
		t.Errorf("a GIF over the side limit says %q", problem)
	}

	// One file that is not a picture may weigh ten megabytes, and one more
	// says so before it is read.
	large := filepath.Join(t.TempDir(), "large.txt")
	file, err := os.Create(large)
	if err != nil {
		t.Fatalf("Create(%s): %v", large, err)
	}
	if err := file.Truncate(maxComposerAttachmentBytes + 1); err != nil {
		t.Fatalf("Truncate(%s): %v", large, err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("Close(%s): %v", large, err)
	}
	model.attachFiles([]string{large})
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.composerNotice.Peek(), "at most")
	}, "a file over the attachment limit says why it stayed out")
	if len(composerImages(model)) != 0 {
		t.Errorf("a file over the attachment limit was taken")
	}

	// Two files of seven megabytes fit a message of twenty; the third goes
	// over the total and says so, keeping the two.
	model.setComposerImages(nil)
	model.composerNotice.Set("")
	seven := bytes.Repeat([]byte("a"), 7<<20)
	batch := []imageSource{
		{Name: "a.txt", Data: seven},
		{Name: "b.txt", Data: seven},
		{Name: "c.txt", Data: seven},
	}
	if problem := model.attachImages(batch); problem != "" {
		t.Fatalf("three files under the count limit said %q", problem)
	}
	waitUntil(t, tt, 10*time.Second, func() bool {
		held := composerImages(model)
		if len(held) != 2 {
			return false
		}
		for _, entry := range held {
			if entry.Preparing {
				return false
			}
		}
		return strings.Contains(model.composerNotice.Peek(), "together")
	}, "the third file goes over the total limit and says so")
}

// TestImageFormatIsReadFromTheBytes proves the window reads the format of an
// image and the type of a file the way the daemon does, from what the file
// holds and its name.
func TestImageFormatIsReadFromTheBytes(t *testing.T) {
	if got := imageMIME(testImage(t, 2, 2)); got != "image/png" {
		t.Errorf("imageMIME(PNG bytes) = %q", got)
	}
	if got := imageMIME([]byte("just a line of text")); got != "" {
		t.Errorf("imageMIME(text) = %q, want no format", got)
	}
	if got := attachmentMIMEType("notes.md", "", []byte("# Notes\n")); got != "text/markdown" {
		t.Errorf("attachmentMIMEType(notes.md) = %q", got)
	}
	if got := attachmentMIMEType("data", "", []byte(`{"ok":true}`)); got != "application/json" {
		t.Errorf("attachmentMIMEType(JSON without an extension) = %q", got)
	}
	if got := attachmentMIMEType("report.pdf", "", []byte("%PDF-1.7\n1 0 obj\n")); got != "application/pdf" {
		t.Errorf("attachmentMIMEType(report.pdf) = %q", got)
	}
	if got := attachmentMIMEType("drawing.svg", "", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)); got != "image/svg+xml" {
		t.Errorf("attachmentMIMEType(drawing.svg) = %q", got)
	}
	if got := attachmentMIMEType("bundle.gz", "", []byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 3}); got != "application/gzip" {
		t.Errorf("attachmentMIMEType(bundle.gz) = %q", got)
	}
	if got := attachmentMIMEType("plan.docx", "", testZip(t, "word/document.xml")); got != mimeDOCX {
		t.Errorf("attachmentMIMEType(plan.docx) = %q", got)
	}
	if got := attachmentMIMEType("bundle.zip", "", testZip(t, "readme.txt")); got != "application/zip" {
		t.Errorf("attachmentMIMEType(bundle.zip) = %q", got)
	}
	if got := attachmentMIMEType("blob.bin", "", []byte{0x00, 0x01, 0x02, 0xff}); got != "" {
		t.Errorf("attachmentMIMEType(binary junk) = %q, want no supported type", got)
	}
	if got := attachmentMIMEType("program", "", testImage(t, 2, 2)); got != "image/png" {
		t.Errorf("attachmentMIMEType(PNG without an extension) = %q", got)
	}
	if got := attachmentKindLabel("notes.md", "text/markdown"); got != "Markdown" {
		t.Errorf("attachmentKindLabel(notes.md) = %q", got)
	}
	if got := attachmentKindLabel("app.log", "text/plain"); got != "Log" {
		t.Errorf("attachmentKindLabel(app.log) = %q", got)
	}
	if got := attachmentKindLabel("main.go", "text/x-go"); got != "Go" {
		t.Errorf("attachmentKindLabel(main.go) = %q", got)
	}
	if got := attachmentIcon("main.go", "text/x-go"); got != "editor" || iconSVG(got) == nil {
		t.Errorf("attachmentIcon(main.go) = %q", got)
	}
	if got := attachmentIcon("run.sh", "text/x-shellscript"); got != "terminal" || iconSVG(got) == nil {
		t.Errorf("attachmentIcon(run.sh) = %q", got)
	}
	if got := attachmentIcon("index.html", "text/html"); got != "browser" || iconSVG(got) == nil {
		t.Errorf("attachmentIcon(index.html) = %q", got)
	}
	if got := attachmentIcon("report.pdf", "application/pdf"); got != "files" || iconSVG(got) == nil {
		t.Errorf("attachmentIcon(report.pdf) = %q", got)
	}
}

// TestConversationImagesOfTheComposerBelongToTheirConversation proves a file
// chosen in one conversation is neither shown nor sent in another, is still
// there when its own conversation comes back, and that the picture opened at
// full size closes with the transcript it belongs to.
func TestConversationImagesOfTheComposerBelongToTheirConversation(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	first := model.composerSession()
	picture := testImage(t, 10, 10)
	model.setComposerImages([]composerImage{
		{ID: 1, Name: "a.png", MIMEType: "image/png", Data: picture, Bitmap: decodeImage(picture, composerThumbSide)},
		{ID: 2, Name: "notes.md", MIMEType: "text/markdown", Data: []byte("# Notes\n")},
	})
	// The picture that is open belongs to this transcript.
	conversation := model.Shell().Stage().Conversation()
	conversation.AppendMessage(stage.BotMessage{
		ID: "with-an-image", SessionID: first, Author: "You", FromUser: true, Timestamp: fixedNow(),
		Attachments: []stage.MessageImage{model.keepLocalImage("belongs-image-1", testImage(t, 20, 20))},
	})
	model.refresh()
	tt.Frame()
	click(t, tt, "Image 1 of 1")
	tt.Frame()
	if model.openedImage.Peek() == "" {
		t.Fatal("the image did not open")
	}

	other := ""
	for _, session := range model.Shell().Sessions() {
		if session.ID != first {
			other = session.ID
			break
		}
	}
	if other == "" {
		t.Fatal("the demo workspace holds no second session")
	}
	switchTo := func(id string) {
		t.Helper()
		model.act(func() error {
			_, err := model.Shell().SelectChannel(id)
			return err
		})
		tt.Frame()
	}

	switchTo(other)
	if model.composerSession() != other {
		t.Fatalf("the window still writes to %q", model.composerSession())
	}
	if got := len(composerImages(model)); got != 0 {
		t.Errorf("the second conversation holds %d attachments of the first", got)
	}
	if _, ok := tt.Find("Attached a.png"); ok {
		t.Error("the first conversation's image is shown in the second one")
	}
	if _, ok := tt.Find("Attached notes.md"); ok {
		t.Error("the first conversation's file is shown in the second one")
	}
	if len(model.composerAttachmentPayloads()) != 0 {
		t.Error("a message written in the second conversation would carry the first one's attachments")
	}
	if got := model.openedImage.Peek(); got != "" {
		t.Errorf("the opened image stayed open as %q", got)
	}

	switchTo(first)
	if got := len(composerImages(model)); got != 2 {
		t.Errorf("the first conversation holds %d attachments after coming back, want 2", got)
	}
	if _, ok := tt.Find("Attached a.png"); !ok {
		t.Errorf("the image of the first conversation did not come back (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Attached notes.md"); !ok {
		t.Errorf("the file of the first conversation did not come back (texts %q)", tt.Texts())
	}
}

// TestSendAFailedSendHandsItsImagesBackToTheConversationItWasWrittenFor proves
// a message that did not go out never puts its pictures or files into the
// composer of another conversation a person moved to meanwhile.
func TestSendAFailedSendHandsItsImagesBackToTheConversationItWasWrittenFor(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	first := model.composerSession()
	other := ""
	for _, session := range model.Shell().Sessions() {
		if session.ID != first {
			other = session.ID
			break
		}
	}
	if other == "" {
		t.Fatal("the demo workspace holds no second session")
	}
	model.act(func() error {
		_, err := model.Shell().SelectChannel(other)
		return err
	})
	tt.Frame()

	picture := testImage(t, 8, 8)
	model.restoreImagesTo(first, [][]byte{picture})
	model.restoreAttachmentsTo(first, []attachmentPayload{{
		Name: "notes.md", MIMEType: "text/markdown", Data: []byte("# Notes\n"),
	}})
	waitUntil(t, tt, 5*time.Second, func() bool {
		held := imagesOfSession(model, first)
		if len(held) != 2 {
			return false
		}
		for _, entry := range held {
			if entry.Preparing {
				return false
			}
		}
		return true
	}, "the attachments of the failed message were not handed back")
	if got := len(composerImages(model)); got != 0 {
		t.Errorf("the composer of the other conversation holds %d attachments", got)
	}
	if _, ok := tt.Find("Attached Image"); ok {
		t.Error("a handed back image landed in the wrong composer")
	}
	if _, ok := tt.Find("Attached notes.md"); ok {
		t.Error("a handed back file landed in the wrong composer")
	}

	model.act(func() error {
		_, err := model.Shell().SelectChannel(first)
		return err
	})
	tt.Frame()
	held := composerImages(model)
	if len(held) != 2 {
		t.Fatalf("the conversation that wrote the message holds %d attachments, want 2", len(held))
	}
	if held[1].Name != "notes.md" || held[1].MIMEType != "text/markdown" {
		t.Errorf("the handed back file is %q as %q, want notes.md as Markdown", held[1].Name, held[1].MIMEType)
	}
}

// imagesOfSession answers the attachments the composer holds for one
// conversation.
func imagesOfSession(model *Model, sessionID string) []composerImage {
	return model.composerImagesOf(sessionID)
}

// TestConversationTranscriptTellsLoadingFromFailureFromReady proves the three
// states of one image of a message say what they are: a picture still being
// read, one that can not be shown with the reason, and one that is there.
func TestConversationTranscriptTellsLoadingFromFailureFromReady(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	conversation := model.Shell().Stage().Conversation()
	model.images.begin("still-coming")
	model.images.finish("gone-for-good", nil, nil, "This image can not be loaded.")
	conversation.AppendMessage(stage.BotMessage{
		ID: "with-three", SessionID: demoGenUIConversationSession, Author: "You", FromUser: true,
		Timestamp: fixedNow(),
		Attachments: []stage.MessageImage{
			{ID: "still-coming", MIMEType: "image/png", Bytes: 200, Width: 20, Height: 10},
			{ID: "gone-for-good", MIMEType: "image/jpeg", Bytes: 200, Width: 20, Height: 10},
			model.keepLocalImage("ready-one", testImage(t, 20, 10)),
		},
	})
	model.refresh()
	tt.Frame()

	if !tt.HasText("Loading the image") {
		t.Errorf("the picture being read says nothing about it (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Image 1 of 3. Loading"); !ok {
		t.Errorf("the picture being read is not named as loading (texts %q)", tt.Texts())
	}
	if !tt.HasText("This image can not be loaded.") {
		t.Errorf("the picture that failed does not say why (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("JPEG image. This image can not be loaded."); !ok {
		t.Errorf("the failed picture keeps no box of its own (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Image 3 of 3"); !ok {
		t.Errorf("the picture that is there has no thumbnail (texts %q)", tt.Texts())
	}
}

// TestAttachmentComposerThumbnailOpensLightbox proves a thumbnail of the
// composer opens at full size, says what it is, and closes again.
func TestAttachmentComposerThumbnailOpensLightbox(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	picture := testImage(t, 48, 24)
	model.setComposerImages([]composerImage{{
		ID: 42, Name: "shot.png", MIMEType: "image/png", Data: picture, Bitmap: decodeImage(picture, composerThumbSide),
	}})
	tt.Frame()

	click(t, tt, "Attached shot.png")
	tt.Frame()
	if model.openedImage.Peek() == "" {
		t.Fatal("clicking composer thumbnail did not open lightbox")
	}
	if !tt.HasText("shot.png") || !tt.HasText("48 x 24") {
		t.Errorf("composer lightbox missing metadata (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Close the image"); !ok {
		t.Errorf("composer lightbox missing close button (texts %q)", tt.Texts())
	}
	click(t, tt, "Close the image")
	tt.Frame()
	if model.openedImage.Peek() != "" {
		t.Errorf("composer lightbox stayed open as %q", model.openedImage.Peek())
	}
}

// TestAttachmentDropKeepsTheDraftAndAttachesEveryFile proves one drop carries
// every supported file as an attachment of its own: a picture as a thumbnail,
// a file as a card with its name, type and size, and neither of them is
// written into the words of the message.
func TestAttachmentDropKeepsTheDraftAndAttachesEveryFile(t *testing.T) {
	model, tt := conversationWindow(t)
	model.composerDraft.Set("Explain this file")
	content := "# Notes\n"
	note := testTextFile(t, "notes.md", content)
	picture := testImageFile(t, "shot.png", 8, 8)

	tt.DropFiles(composerArea(t, tt), note, picture)
	waitUntil(t, tt, 5*time.Second, func() bool {
		held := composerImages(model)
		if len(held) != 2 {
			return false
		}
		for _, entry := range held {
			if entry.Preparing {
				return false
			}
		}
		return true
	}, "the dropped files reach the composer")
	tt.Frame()

	if got := model.composerDraft.Peek(); got != "Explain this file" {
		t.Errorf("the draft after dropping files = %q, want the words it already held", got)
	}
	if got := model.composerNotice.Peek(); got != "" {
		t.Errorf("dropping supported files said %q, want no sentence at all", got)
	}
	held := composerImages(model)
	if held[0].Name != "notes.md" || held[0].MIMEType != "text/markdown" {
		t.Errorf("the dropped file is %q as %q, want notes.md as Markdown", held[0].Name, held[0].MIMEType)
	}
	if string(held[0].Data) != content {
		t.Errorf("the dropped file carries %q, want its bytes", held[0].Data)
	}
	if held[0].Bitmap != nil {
		t.Error("a file that is not a picture got a thumbnail")
	}
	if held[1].Name != "shot.png" || held[1].MIMEType != "image/png" || held[1].Bitmap == nil {
		t.Errorf("the dropped picture is %q as %q with thumbnail %v", held[1].Name, held[1].MIMEType, held[1].Bitmap != nil)
	}
	if !tt.HasText("Attached files") {
		t.Errorf("the composer does not show the row of attachments (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Attached notes.md"); !ok {
		t.Errorf("the composer shows no card for the file (texts %q)", tt.Texts())
	}
	if !tt.HasText("Markdown · 8 bytes") {
		t.Errorf("the card of the file does not say its type and size (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Attached shot.png"); !ok {
		t.Errorf("the composer shows no thumbnail for the picture (texts %q)", tt.Texts())
	}
}

// TestAttachmentDropReportsAFolderWithoutDroppingTheBatch proves a folder
// dropped with files says so in one sentence, and the valid files of the same
// batch still reach the composer.
func TestAttachmentDropReportsAFolderWithoutDroppingTheBatch(t *testing.T) {
	model, tt := conversationWindow(t)
	folder := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", folder, err)
	}
	note := testTextFile(t, "notes.md", "# Notes\n")
	picture := testImageFile(t, "shot.png", 8, 8)

	tt.DropFiles(composerArea(t, tt), folder, note, picture)
	waitUntil(t, tt, 5*time.Second, func() bool {
		held := composerImages(model)
		if len(held) != 2 {
			return false
		}
		for _, entry := range held {
			if entry.Preparing {
				return false
			}
		}
		return true
	}, "the valid files of the batch reach the composer")
	tt.Frame()

	if got := model.composerNotice.Peek(); !strings.Contains(got, "docs is a folder. Folders can not be attached.") {
		t.Errorf("dropping a folder says %q, want the folder sentence", got)
	}
	if !tt.HasText("docs is a folder. Folders can not be attached.") {
		t.Errorf("the composer does not show the folder sentence (texts %q)", tt.Texts())
	}
	if got := model.composerDraft.Peek(); got != "" {
		t.Errorf("the draft after dropping a folder = %q, want it empty", got)
	}
	held := composerImages(model)
	if held[0].Name != "notes.md" || held[1].Name != "shot.png" {
		t.Errorf("the files of the batch are %q and %q", held[0].Name, held[1].Name)
	}
}

// TestAttachmentDialogOffersEverySupportedKind proves the attachment dialog
// names the file kinds the daemon takes, offers all files as well, and that a
// pick of several kinds lands as attachments. A dialog that can not open says
// so in the composer.
func TestAttachmentDialogOffersEverySupportedKind(t *testing.T) {
	filters := attachmentDialogFilters()
	byName := map[string][]string{}
	for _, filter := range filters {
		byName[filter.Name] = filter.Extensions
	}
	for _, name := range []string{
		"All Supported Files", "Images", "PDF", "Text and Markdown",
		"Data and Config", "Source Code", "Office", "Archives", "All Files",
	} {
		if _, ok := byName[name]; !ok {
			t.Errorf("the attachment dialog offers no %q filter (has %v)", name, filters)
		}
	}
	hasExtension := func(filter, extension string) bool {
		for _, got := range byName[filter] {
			if got == extension {
				return true
			}
		}
		return false
	}
	for _, extension := range []string{
		"png", "jpg", "jpeg", "gif", "webp", "pdf", "md", "markdown", "txt", "log",
		"json", "yaml", "yml", "toml", "xml", "csv", "tsv", "go", "py", "ts", "rs",
		"docx", "xlsx", "pptx", "zip", "gz",
	} {
		if !hasExtension("All Supported Files", extension) {
			t.Errorf("All Supported Files hides %q, which the daemon takes", extension)
		}
	}
	if got := byName["All Files"]; len(got) != 1 || got[0] != "*" {
		t.Errorf("All Files offers %v, want every file", got)
	}
	if got := byName["Images"]; len(got) != len(attachmentImageExtensions) {
		t.Errorf("Images offers %v", got)
	}

	model, tt := conversationWindow(t)
	note := testTextFile(t, "notes.md", "# Notes\n")
	data := testTextFile(t, "data.json", `{"ok":true}`)
	picture := testImageFile(t, "shot.png", 8, 8)
	model.pickAttachmentFiles = func() ([]string, error) { return []string{note, data, picture}, nil }
	click(t, tt, "Attach images")
	waitUntil(t, tt, 5*time.Second, func() bool {
		held := composerImages(model)
		if len(held) != 3 {
			return false
		}
		for _, entry := range held {
			if entry.Preparing {
				return false
			}
		}
		return true
	}, "the picked files reach the composer")
	held := composerImages(model)
	want := []struct{ name, mime string }{
		{"notes.md", "text/markdown"},
		{"data.json", "application/json"},
		{"shot.png", "image/png"},
	}
	for index, expected := range want {
		if held[index].Name != expected.name || held[index].MIMEType != expected.mime {
			t.Errorf("picked attachment %d is %q as %q, want %q as %q",
				index, held[index].Name, held[index].MIMEType, expected.name, expected.mime)
		}
	}

	model.pickAttachmentFiles = func() ([]string, error) { return nil, errors.New("boom") }
	click(t, tt, "Attach images")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.composerNotice.Peek(), "The attachments could not be picked: boom")
	}, "a picker that can not open says so")
}

// TestAttachmentTranscriptShowsFileCards proves the transcript draws a file of
// a message as a card with its vector icon, name, type and size, beside the
// thumbnails of the pictures, and that the cards do not count as pictures.
func TestAttachmentTranscriptShowsFileCards(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	conversation := model.Shell().Stage().Conversation()
	conversation.AppendMessage(stage.BotMessage{
		ID: "with-files", SessionID: demoGenUIConversationSession, Author: "You", FromUser: true,
		Timestamp: fixedNow(),
		Attachments: []stage.MessageImage{
			model.keepLocalImage("file-message-image", testImage(t, 20, 10)),
			{ID: "file-1", Name: "notes.md", MIMEType: "text/markdown", Bytes: 2048},
			{ID: "file-2", Name: "report.pdf", MIMEType: "application/pdf", Bytes: 3 << 20},
		},
	})
	model.refresh()
	tt.Frame()

	if !tt.HasText("Attachments of the message") {
		t.Errorf("the transcript does not name the attachments (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Image 1 of 1"); !ok {
		t.Errorf("the picture of the message has no thumbnail (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("File attachment 1 of 2"); !ok {
		t.Errorf("the first file has no card (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("File attachment 2 of 2"); !ok {
		t.Errorf("the second file has no card (texts %q)", tt.Texts())
	}
	for _, want := range []string{"notes.md", "Markdown · 2 KB", "report.pdf", "PDF · 3.0 MB"} {
		if !tt.HasText(want) {
			t.Errorf("the file cards do not show %q (texts %q)", want, tt.Texts())
		}
	}

	// A picture still opens at full size beside the file cards.
	click(t, tt, "Image 1 of 1")
	tt.Frame()
	if model.openedImage.Peek() == "" {
		t.Error("clicking the picture beside a file card did not open the lightbox")
	}
}

// TestSendAttachmentOnlyMessageStartsASessionNamedAfterItsFile proves a
// message that carries one file and no words reaches the daemon, starts a
// session named after the file, and arrives with its name and type.
func TestSendAttachmentOnlyMessageStartsASessionNamedAfterItsFile(t *testing.T) {
	daemon, _, _, _, _ := startSeededDaemon(t, false)
	stub := &agentStub{agents: []daemonlink.ACPAgent{{ID: "claude", DisplayName: "Claude Code", Installed: true}}}
	link := stub.front(t, daemon.Socket)
	model, tt := openLiveWindow(t, Options{Link: link})
	click(t, tt, "New session")
	// Keep the session on the main project directory: agentStub forwards
	// session.create params through map[string]string and cannot preserve
	// boolean worktree=true.
	model.worktree.userOverridden = true
	model.worktree.own = false

	content := "# Notes\n\nSome words."
	note := testTextFile(t, "notes.md", content)
	tt.DropFiles(composerArea(t, tt), note)
	waitUntil(t, tt, 5*time.Second, func() bool {
		held := composerImages(model)
		return len(held) == 1 && !held[0].Preparing
	}, "the dropped file reaches the composer")
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Key(0, ui.KeyEnter)

	sessionID := ""
	waitUntil(t, tt, 15*time.Second, func() bool {
		for _, session := range model.Shell().Sessions() {
			if session.Title == "notes.md" {
				sessionID = session.ID
				return true
			}
		}
		return false
	}, "a message of one file starts a session named after it")

	// The session is listed as soon as it is made, and the message of the send
	// that made it is stored a moment after: the transcript is read again until
	// the message is there, the way the window reads it, and the deadline keeps
	// a message that never arrives a failure.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var messages []daemonlink.SessionMessage
	for {
		read, err := link.Messages(ctx, sessionID)
		if err != nil {
			t.Fatalf("Messages(%s): %v", sessionID, err)
		}
		messages = read
		if len(messages) == 1 || ctx.Err() != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(messages) != 1 {
		t.Fatalf("the new session holds %d messages, want 1", len(messages))
	}
	message := messages[0]
	if strings.TrimSpace(message.Text) != "" {
		t.Errorf("a message of one file carries the text %q", message.Text)
	}
	if len(message.Attachments) != 1 {
		t.Fatalf("the message carries %d attachments, want 1", len(message.Attachments))
	}
	attachment := message.Attachments[0]
	if attachment.Name != "notes.md" || attachment.MIMEType != "text/markdown" {
		t.Errorf("the stored attachment is %q as %q, want notes.md as Markdown", attachment.Name, attachment.MIMEType)
	}
	if attachment.Bytes != len(content) {
		t.Errorf("the stored attachment holds %d bytes, want %d", attachment.Bytes, len(content))
	}
}

// TestSendFailureHandsBackFilesWithTheirNames proves a send the daemon refuses
// puts the words and every attachment back into the composer of the
// conversation, keeping the original file names.
func TestSendFailureHandsBackFilesWithTheirNames(t *testing.T) {
	host := newPlanCardFakeHost(t)
	host.failSend("the session is gone")
	model := planCardLiveModel(t, host)
	sessions := model.Shell().Sessions()
	if len(sessions) == 0 {
		t.Fatal("demo shell has no sessions")
	}
	if _, err := model.Shell().SelectChannel(sessions[0].ID); err != nil {
		t.Fatalf("SelectChannel(%q): %v", sessions[0].ID, err)
	}
	model.refresh()

	picture := testImageFile(t, "shot.png", 8, 8)
	note := testTextFile(t, "notes.md", "# Notes\n")
	model.attachFiles([]string{picture, note})
	if len(composerImages(model)) != 2 {
		t.Fatalf("attachments chosen = %d, want 2", len(composerImages(model)))
	}
	payloads := model.composerAttachmentPayloads()
	model.setComposerImages(nil)
	model.sendMessageAttachments("Look at these", payloads)

	if got := model.composerDraft.Peek(); got != "Look at these" {
		t.Errorf("the text handed back = %q", got)
	}
	if !strings.Contains(model.status.Peek(), "Message not sent: the session is gone") {
		t.Errorf("the status says %q, want the refused send", model.status.Peek())
	}
	held := composerImages(model)
	if len(held) != 2 {
		t.Fatalf("attachments handed back = %d, want 2", len(held))
	}
	if held[0].Name != "shot.png" || held[0].MIMEType != "image/png" || held[0].Bitmap == nil {
		t.Errorf("the handed back picture is %q as %q with thumbnail %v", held[0].Name, held[0].MIMEType, held[0].Bitmap != nil)
	}
	if held[1].Name != "notes.md" || held[1].MIMEType != "text/markdown" || string(held[1].Data) != "# Notes\n" {
		t.Errorf("the handed back file is %q as %q with %q", held[1].Name, held[1].MIMEType, held[1].Data)
	}
	if host.sendCount() != 1 {
		t.Errorf("session.send calls = %d, want 1", host.sendCount())
	}
}

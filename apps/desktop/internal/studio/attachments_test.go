package studio

import (
	"bytes"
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

// composerImages answers the images the composer of the open conversation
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

// TestComposerTakesImagesFromTheDialogTheDropAndAPaste proves the three ways an
// image reaches the composer, and that the button of one takes it out again.
func TestComposerTakesImagesFromTheDialogTheDropAndAPaste(t *testing.T) {
	model, tt := conversationWindow(t)
	picked := testImageFile(t, "picked.png", 8, 8)
	model.pickImages = func() ([]string, error) { return []string{picked}, nil }

	click(t, tt, "Attach images")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(composerImages(model)) == 1 },
		"the picked image reaches the composer")
	if got := composerImages(model)[0].Name; got != "picked.png" {
		t.Errorf("the picked image is named %q, want the file's name", got)
	}
	if !tt.HasText("Attached images") {
		t.Errorf("the composer does not show the images it holds (texts %q)", tt.Texts())
	}

	// A file dragged over the composer says where it will land, and lands.
	dropped := testImageFile(t, "dropped.png", 9, 7)
	at := composerArea(t, tt)
	tt.DragFiles(at)
	tt.Frame()
	if !tt.HasText("Drop images to attach them") {
		t.Errorf("dragging files over the composer showed no hint (texts %q)", tt.Texts())
	}
	tt.DropFiles(at, dropped)
	waitUntil(t, tt, 5*time.Second, func() bool { return len(composerImages(model)) == 2 },
		"the dropped image reaches the composer")

	// A pasted image attaches itself, and the paste is not left as text.
	pasted := testImage(t, 10, 6)
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pasted))))
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Command("paste")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(composerImages(model)) == 3 },
		"the pasted image reaches the composer")
	tt.Frame()
	if draft := model.composerDraft.Peek(); draft != "" {
		t.Errorf("a pasted image left the text %q in the composer", draft)
	}

	// The button beside each image takes that image out, and the others stay.
	click(t, tt, "Remove image 2 of 3")
	tt.Frame()
	if len(composerImages(model)) != 2 {
		t.Fatalf("images after removing one = %d, want 2", len(composerImages(model)))
	}
	if got := composerImages(model)[1].Name; got != "Pasted image" {
		t.Errorf("removing the middle image kept %q second, want the pasted one", got)
	}
}

// TestPastedTextStaysText proves a paste of text is the paste of text it always
// was: no image is taken, and the text lands in the field.
func TestPastedTextStaysText(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.SetClipboardData(transfer.TextData("paste this line"))
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Command("paste")
	tt.Frame()
	if len(composerImages(model)) != 0 {
		t.Errorf("a paste of text attached %d images", len(composerImages(model)))
	}
	if got := model.composerDraft.Peek(); got != "paste this line" {
		t.Errorf("composer draft after a paste of text = %q", got)
	}
}

// TestAFileThatIsNotAnImageIsRefused proves a file is read for what it holds,
// not for the name it has, and that the sentence says why it stayed out.
func TestAFileThatIsNotAnImageIsRefused(t *testing.T) {
	model, tt := conversationWindow(t)
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, []byte("this is not a picture"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	tt.DropFiles(composerArea(t, tt), path)
	waitUntil(t, tt, 5*time.Second, func() bool { return model.composerNotice.Peek() != "" },
		"the refused file says why")
	tt.Frame()
	if len(composerImages(model)) != 0 {
		t.Errorf("a text file was attached as an image")
	}
	if !tt.HasText("Only PNG, JPEG, GIF and WebP images can be attached.") {
		t.Errorf("the composer does not say why the file stayed out (texts %q)", tt.Texts())
	}
}

// TestAComposerOfImagesSendsAMessage proves a message may be images alone, and
// that the transcript then holds them.
func TestAComposerOfImagesSendsAMessage(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	before := len(model.Shell().Stage().Conversation().Entries())
	model.setComposerImages([]composerImage{{Name: "shot.png", Data: testImage(t, 12, 9)}})
	tt.Frame()
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Key(0, ui.KeyEnter)
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(model.Shell().Stage().Conversation().Entries()) == before+1
	}, "a message of images alone reaches the transcript")

	entries := model.Shell().Stage().Conversation().Entries()
	message := entries[len(entries)-1].Message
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
	if !tt.HasText("Images of the message") {
		t.Errorf("the transcript does not show the images (texts %q)", tt.Texts())
	}
}

// TestTheTranscriptShowsAThumbnailThatOpens proves a stored image is drawn in
// the transcript at its ratio, opens at full size, and closes again.
func TestTheTranscriptShowsAThumbnailThatOpens(t *testing.T) {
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

// TestAnImageThatCanNotBeReadSaysSo proves an image the window can not read
// keeps a box of its own with the sentence that explains it, instead of an
// empty space.
func TestAnImageThatCanNotBeReadSaysSo(t *testing.T) {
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

// TestAMessageThatDidNotGoOutKeepsItsImages proves a send that fails hands the
// images back to the composer, so a retry sends the same picture again.
func TestAMessageThatDidNotGoOutKeepsItsImages(t *testing.T) {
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

// TestTheComposerRefusesMoreThanItCarries proves each limit says so in one
// sentence, and that no image is taken over it.
func TestTheComposerRefusesMoreThanItCarries(t *testing.T) {
	model, _ := conversationWindow(t)
	picture := testImage(t, 4, 4)
	tooMany := make([]imageSource, 0, maxComposerImages+1)
	for index := 0; index <= maxComposerImages; index++ {
		tooMany = append(tooMany, imageSource{Name: fmt.Sprintf("shot-%d.png", index), Data: picture})
	}
	if problem := model.attachImages(tooMany); problem == "" {
		t.Fatal("a message took more images than it carries")
	}
	// Nothing of a batch over the limit is taken: a message either fits whole
	// or says why it does not.
	if len(composerImages(model)) != 0 {
		t.Errorf("images kept = %d, want none of a batch over the limit", len(composerImages(model)))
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
}

// TestImageFormatIsReadFromTheBytes proves the window reads the format of an
// image the way the daemon does, from what the file holds.
func TestImageFormatIsReadFromTheBytes(t *testing.T) {
	if got := imageMIME(testImage(t, 2, 2)); got != "image/png" {
		t.Errorf("imageMIME(PNG bytes) = %q", got)
	}
	if got := imageMIME([]byte("just a line of text")); got != "" {
		t.Errorf("imageMIME(text) = %q, want no format", got)
	}
}

// TestTheImagesOfTheComposerBelongToTheirConversation proves a picture chosen
// in one conversation is neither shown nor sent in another, is still there when
// its own conversation comes back, and that the picture opened at full size
// closes with the transcript it belongs to.
func TestTheImagesOfTheComposerBelongToTheirConversation(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	first := model.composerSession()
	picture := testImage(t, 10, 10)
	model.setComposerImages([]composerImage{{
		ID: 1, Name: "a.png", Data: picture, Bitmap: decodeImage(picture, composerThumbSide),
	}})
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
		t.Errorf("the second conversation holds %d images of the first", got)
	}
	if _, ok := tt.Find("Attached a.png"); ok {
		t.Error("the first conversation's image is shown in the second one")
	}
	if len(model.composerImageBytes()) != 0 {
		t.Error("a message written in the second conversation would carry the first one's image")
	}
	if got := model.openedImage.Peek(); got != "" {
		t.Errorf("the opened image stayed open as %q", got)
	}

	switchTo(first)
	if got := len(composerImages(model)); got != 1 {
		t.Errorf("the first conversation holds %d images after coming back, want 1", got)
	}
	if _, ok := tt.Find("Attached a.png"); !ok {
		t.Errorf("the image of the first conversation did not come back (texts %q)", tt.Texts())
	}
}

// TestAFailedSendHandsItsImagesBackToTheConversationItWasWrittenFor proves a
// message that did not go out never puts its pictures into the composer of
// another conversation a person moved to meanwhile.
func TestAFailedSendHandsItsImagesBackToTheConversationItWasWrittenFor(t *testing.T) {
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
	waitUntil(t, tt, 5*time.Second, func() bool {
		return len(imagesOfSession(model, first)) == 1 && !imagesOfSession(model, first)[0].Preparing
	}, "the images of the failed message were not handed back")
	if got := len(composerImages(model)); got != 0 {
		t.Errorf("the composer of the other conversation holds %d images", got)
	}
	if _, ok := tt.Find("Attached Image"); ok {
		t.Error("a handed back image landed in the wrong composer")
	}

	model.act(func() error {
		_, err := model.Shell().SelectChannel(first)
		return err
	})
	tt.Frame()
	if got := len(composerImages(model)); got != 1 {
		t.Errorf("the conversation that wrote the message holds %d images, want 1", got)
	}
}

// imagesOfSession answers the images the composer holds for one conversation.
func imagesOfSession(model *Model, sessionID string) []composerImage {
	return model.composerImagesOf(sessionID)
}

// TestTheTranscriptTellsLoadingFromFailureFromReady proves the three states of
// one image of a message say what they are: a picture still being read, one
// that can not be shown with the reason, and one that is there.
func TestTheTranscriptTellsLoadingFromFailureFromReady(t *testing.T) {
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

func TestComposerThumbnailOpensLightbox(t *testing.T) {
	model, tt := conversationWindow(t)
	click(t, tt, "studio-native-app")
	picture := testImage(t, 48, 24)
	model.setComposerImages([]composerImage{{
		ID: 42, Name: "shot.png", Data: picture, Bitmap: decodeImage(picture, composerThumbSide),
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

// TestAttachedFilesPutThePathsOfFilesThatAreNotImagesIntoTheDraft proves one
// drop carries both kinds of file: a picture is attached as a picture, and a
// file that is not one puts its path into the draft, where the message says
// what it is about, and neither of them is refused.
func TestAttachedFilesPutThePathsOfFilesThatAreNotImagesIntoTheDraft(t *testing.T) {
	model, tt := conversationWindow(t)
	model.composerDraft.Set("Explain this file")
	note := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(note, []byte("# Notes\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", note, err)
	}
	picture := testImageFile(t, "shot.png", 8, 8)

	tt.DropFiles(composerArea(t, tt), note, picture)
	waitUntil(t, tt, 5*time.Second, func() bool { return len(composerImages(model)) == 1 },
		"the dropped picture reaches the composer")
	if got, want := model.composerDraft.Peek(), "Explain this file "+note; got != want {
		t.Errorf("the draft after dropping a file that is not an image = %q, want %q", got, want)
	}
	if got := model.composerNotice.Peek(); got != "" {
		t.Errorf("dropping a file that is not an image said %q, want no sentence at all", got)
	}
	if got := composerImages(model)[0].Name; got != "shot.png" {
		t.Errorf("the dropped picture is named %q, want the file's name", got)
	}
}

// TestAttachedFilesPointAtAFileOfTheProjectByItsRelativePath proves a file
// dropped from inside the folder of the project is named by the path the agent
// reads it under there, and one dropped from anywhere else keeps the path it
// has, each of them apart from what the draft already said.
func TestAttachedFilesPointAtAFileOfTheProjectByItsRelativePath(t *testing.T) {
	model, tt := conversationWindow(t)
	root := t.TempDir()
	model.ws.root = root
	nested := filepath.Join(root, "internal", "main.go")
	if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", filepath.Dir(nested), err)
	}
	if err := os.WriteFile(nested, []byte("package main\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", nested, err)
	}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.go")
	if err := os.WriteFile(elsewhere, []byte("package elsewhere\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", elsewhere, err)
	}

	tt.DropFiles(composerArea(t, tt), nested)
	want := filepath.Join("internal", "main.go")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.composerDraft.Peek() == want },
		"the dropped file of the project puts its relative path into the draft")

	tt.DropFiles(composerArea(t, tt), elsewhere)
	want += " " + elsewhere
	waitUntil(t, tt, 5*time.Second, func() bool { return model.composerDraft.Peek() == want },
		"the file from outside the project is added after the first, apart with a space")
	if got := len(composerImages(model)); got != 0 {
		t.Errorf("the dropped files attached %d images, want none", got)
	}
	if got := model.composerNotice.Peek(); got != "" {
		t.Errorf("dropping files of the project said %q, want no sentence at all", got)
	}
}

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
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.composerImages) == 1 },
		"the picked image reaches the composer")
	if got := model.composerImages[0].Name; got != "picked.png" {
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
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.composerImages) == 2 },
		"the dropped image reaches the composer")

	// A pasted image attaches itself, and the paste is not left as text.
	pasted := testImage(t, 10, 6)
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pasted))))
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Command("paste")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.composerImages) == 3 },
		"the pasted image reaches the composer")
	tt.Frame()
	if draft := model.composerDraft.Peek(); draft != "" {
		t.Errorf("a pasted image left the text %q in the composer", draft)
	}

	// The button beside each image takes that image out, and the others stay.
	click(t, tt, "Remove image 2 of 3")
	tt.Frame()
	if len(model.composerImages) != 2 {
		t.Fatalf("images after removing one = %d, want 2", len(model.composerImages))
	}
	if got := model.composerImages[1].Name; got != "Pasted image" {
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
	if len(model.composerImages) != 0 {
		t.Errorf("a paste of text attached %d images", len(model.composerImages))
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
	if len(model.composerImages) != 0 {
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
	if len(model.composerImages) != 0 {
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
	if len(model.composerImages) != 1 {
		t.Fatalf("images handed back = %d, want 1", len(model.composerImages))
	}
	if got := model.composerDraft.Peek(); got != "send this again" {
		t.Errorf("the text handed back = %q", got)
	}
	if model.composerImages[0].Bitmap == nil {
		t.Error("a handed back image has no preview")
	}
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
	if len(model.composerImages) != 0 {
		t.Errorf("images kept = %d, want none of a batch over the limit", len(model.composerImages))
	}

	model.setComposerImages(nil)
	large := make([]byte, maxComposerImageBytes+1)
	copy(large, picture)
	if problem := model.attachImages([]imageSource{{Name: "huge.png", Data: large}}); !strings.Contains(problem, "at most") {
		t.Errorf("an image over the size limit says %q", problem)
	}
	if len(model.composerImages) != 0 {
		t.Error("an image over the size limit was kept")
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

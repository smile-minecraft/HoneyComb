package studio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// The limits the composer holds to. The daemon checks the same ones for
// itself; the window keeps them so a person learns that an image is too large
// before the message is sent, and in the same words.
const (
	// maxComposerImageBytes bounds one image the composer takes.
	maxComposerImageBytes = 384 << 10
	// maxComposerImages bounds how many images one message carries.
	maxComposerImages = 4
	// maxComposerTotalBytes bounds the images of one message together.
	maxComposerTotalBytes = 512 << 10
)

// The sizes of the previews the window makes of an image.
const (
	// composerThumbSide is the side of a thumbnail in the composer.
	composerThumbSide = 34
	// composerRemoveSize is the side of the remove button of one of them.
	composerRemoveSize = 16
	// transcriptThumbSide bounds a thumbnail in the transcript, which keeps
	// the ratio of the image inside a box of that side.
	transcriptThumbSide = 180
	// imagePreviewSide bounds the image the window shows when a thumbnail is
	// opened.
	imagePreviewSide = 1600
)

// composerImage is one image the composer holds before its message is sent.
type composerImage struct {
	// Name is what the person calls the image: the file it came from, or
	// "Pasted image".
	Name string
	// Data are the bytes the daemon receives.
	Data []byte
	// Bitmap is the preview, nil for an image whose bytes nothing here draws.
	Bitmap *ui.Bitmap
}

// imageSource is one image coming into the composer, from a file, a drop or
// the clipboard.
type imageSource struct {
	Name string
	Data []byte
}

// imageMIME reads the format of an image from its bytes: neither a file name
// nor a type something claims is believed.
func imageMIME(data []byte) string {
	switch kind := http.DetectContentType(data); kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return kind
	}
	return ""
}

// decodeImage makes a preview of an image at most maxSide on each side. An
// image nothing here can draw has no preview, and nil is what its caller shows
// as text.
func decodeImage(data []byte, maxSide int) *ui.Bitmap {
	bitmap, err := ui.DecodeBitmapScaled(data, maxSide)
	if err != nil {
		return nil
	}
	return bitmap
}

// humanSize renders a size the way a sentence about a limit says it.
func humanSize(size int) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%d KB", size>>10)
	}
	return fmt.Sprintf("%d bytes", size)
}

// attachImages adds the images the person picked, dropped or pasted, and
// answers the sentence that says why one of them was left out: empty when the
// composer took every one. Nothing is sent; the images wait in the composer.
func (m *Model) attachImages(sources []imageSource) string {
	held := m.composerImages
	total := 0
	for _, image := range held {
		total += len(image.Data)
	}
	added := make([]composerImage, 0, len(sources))
	for _, source := range sources {
		if len(held)+len(added) >= maxComposerImages {
			return fmt.Sprintf("A message carries at most %d images.", maxComposerImages)
		}
		if imageMIME(source.Data) == "" {
			return "Only PNG, JPEG, GIF and WebP images can be attached."
		}
		if len(source.Data) > maxComposerImageBytes {
			return fmt.Sprintf("%s is %s, and one image can be at most %s.",
				source.Name, humanSize(len(source.Data)), humanSize(maxComposerImageBytes))
		}
		if total+len(source.Data) > maxComposerTotalBytes {
			return fmt.Sprintf("The images of one message can take at most %s together.", humanSize(maxComposerTotalBytes))
		}
		total += len(source.Data)
		added = append(added, composerImage{
			Name: source.Name, Data: source.Data, Bitmap: decodeImage(source.Data, composerThumbSide),
		})
	}
	m.setComposerImages(append(append([]composerImage(nil), held...), added...))
	m.composerNotice.Set("")
	m.refresh()
	return ""
}

// attachFiles attaches the images at paths, the way a drop and the file dialog
// hand them over. A file that is not an image, or is too large, says so and
// stops the rest, so what the person handed over is never partly swallowed.
func (m *Model) attachFiles(paths []string) {
	sources := make([]imageSource, 0, len(paths))
	for _, path := range paths {
		data, err := readImageFile(path)
		if err != nil {
			m.composerNotice.Set(err.Error())
			m.refresh()
			return
		}
		sources = append(sources, imageSource{Name: filepath.Base(path), Data: data})
	}
	if problem := m.attachImages(sources); problem != "" {
		m.composerNotice.Set(problem)
		m.refresh()
	}
}

// readImageFile reads one image file a person handed over. The read is bounded
// by the size of one image, so a file that is not an image at all is never
// swallowed whole.
func readImageFile(path string) ([]byte, error) {
	name := filepath.Base(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%s can not be read.", name)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a folder, not an image.", name)
	}
	if info.Size() > maxComposerImageBytes {
		return nil, fmt.Errorf("%s is %s, and one image can be at most %s.",
			name, humanSize(int(info.Size())), humanSize(maxComposerImageBytes))
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%s can not be read.", name)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxComposerImageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s can not be read.", name)
	}
	if len(data) > maxComposerImageBytes {
		return nil, fmt.Errorf("%s is larger than %s, the most one image can be.", name, humanSize(maxComposerImageBytes))
	}
	return data, nil
}

// attachPastedImage takes the image the clipboard holds, when it holds one,
// and reports whether it took the paste: a paste of text stays exactly as it
// was.
func (m *Model) attachPastedImage(text string) bool {
	if text != "" || m.ctx == nil {
		return false
	}
	data := m.ctx.Clipboard().Data(transfer.PNG)
	raw, err := data.Read(transfer.PNG)
	if err != nil || len(raw) == 0 {
		return false
	}
	if problem := m.attachImages([]imageSource{{Name: "Pasted image", Data: raw}}); problem != "" {
		m.composerNotice.Set(problem)
		m.refresh()
	}
	return true
}

// pickAttachments asks for the image files to attach through the file dialog
// the window was opened with, or the system's.
func (m *Model) pickAttachments() {
	pick := m.pickImages
	if pick == nil {
		pick = nativeImageDialog
	}
	m.async(func() func() {
		paths, err := pick()
		return func() {
			switch {
			case err != nil:
				m.composerNotice.Set("The images could not be picked: " + reason(err))
				m.refresh()
			case len(paths) > 0:
				m.attachFiles(paths)
			}
		}
	})
}

// nativeImageDialog opens the file dialog of the system the window is drawn
// in. A window with no application behind it, as a headless render, has no
// such dialog: it says so instead of taking the process down.
func nativeImageDialog() (paths []string, err error) {
	defer func() {
		if recover() != nil {
			paths, err = nil, errors.New("this window has no file dialog")
		}
	}()
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: "Attach images", ButtonLabel: "Attach",
		Message: "Choose the images the message carries.",
		Filters: []mygo.FileFilter{{
			Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "gif", "webp"},
		}},
		Multiple: true,
	})
}

// removeComposerImage takes one image out of the composer.
func (m *Model) removeComposerImage(index int) {
	if index < 0 || index >= len(m.composerImages) {
		return
	}
	kept := append([]composerImage(nil), m.composerImages[:index]...)
	kept = append(kept, m.composerImages[index+1:]...)
	m.setComposerImages(kept)
	m.composerNotice.Set("")
	m.refresh()
}

// setComposerImages replaces the images of the composer and tells the views
// that show them to build again.
func (m *Model) setComposerImages(images []composerImage) {
	m.composerImages = images
	if m.composerImagesRev != nil {
		m.composerImagesRev.Set(m.composerImagesRev.Peek() + 1)
	}
}

// composerImageBytes answers the bytes of the images the composer holds: what
// a message sends travels with the message.
func (m *Model) composerImageBytes() [][]byte {
	if len(m.composerImages) == 0 {
		return nil
	}
	data := make([][]byte, 0, len(m.composerImages))
	for _, image := range m.composerImages {
		data = append(data, image.Data)
	}
	return data
}

// restoreImages puts images a failed send handed back into the composer, so a
// message that could not go out is not lost either.
func (m *Model) restoreImages(images [][]byte) {
	if len(images) == 0 {
		return
	}
	sources := make([]imageSource, 0, len(images))
	for _, data := range images {
		sources = append(sources, imageSource{Name: "Image", Data: data})
	}
	_ = m.attachImages(sources)
}

// sessionTitleOf names a session after the message that started it. A message
// that carries images alone says so, so no session is left without a name.
func sessionTitleOf(text string, images [][]byte) string {
	if title := sessionTitle(text); title != "" {
		return title
	}
	if len(images) > 0 {
		return "Images"
	}
	return ""
}

// keepLocalImage keeps the bytes of an image the demo workspace shows, and
// answers the reference a transcript message carries for it.
func (m *Model) keepLocalImage(id string, data []byte) stage.MessageImage {
	bitmap := decodeImage(data, transcriptThumbSide)
	width, height := 0, 0
	if bitmap != nil {
		w, h := ui.ImageSize(bitmap)
		width, height = int(w), int(h)
	}
	m.images.finish(id, data, bitmap, "")
	return stage.MessageImage{
		ID: id, MIMEType: imageMIME(data), Bytes: len(data), Width: width, Height: height,
	}
}

// imageState is what the window knows about one image of the transcript.
type imageState struct {
	// Bitmap is the thumbnail of the image, nil until it is read, or when
	// nothing here can draw it.
	Bitmap *ui.Bitmap
	// Big is the image at the size it is opened in, nil until it is opened.
	Big *ui.Bitmap
	// Data are the bytes of the image, nil until they are read.
	Data []byte
	// Problem says why the image can not be shown: it is the text that stands
	// in its place.
	Problem string
	// Loading is set while the window reads the image.
	Loading bool
}

// stamp is a short value that changes whenever what the window knows about an
// image does, so a view that shows it builds again: an entry's digest carries
// it.
func (st imageState) stamp() string {
	switch {
	case st.Problem != "":
		return "failed"
	case st.Bitmap != nil || len(st.Data) > 0:
		return "ready"
	case st.Loading:
		return "loading"
	}
	return "none"
}

// transcriptImages keeps the images of the transcript the window read, by the
// name the daemon gives them: an image is named by its content, so the same
// picture is read once however many messages carry it.
type transcriptImages struct {
	mu     sync.Mutex
	states map[string]imageState
}

// get answers what is known about one image.
func (c *transcriptImages) get(id string) imageState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.states[id]
}

// begin marks an image as being read, and reports whether this call is the one
// that starts it: only the first is.
func (c *transcriptImages) begin(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states == nil {
		c.states = map[string]imageState{}
	}
	state := c.states[id]
	if state.stamp() != "none" {
		return false
	}
	state.Loading = true
	c.states[id] = state
	return true
}

// finish records an image, or why it can not be read.
func (c *transcriptImages) finish(id string, data []byte, bitmap *ui.Bitmap, problem string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states == nil {
		c.states = map[string]imageState{}
	}
	state := c.states[id]
	state.Loading = false
	state.Problem = problem
	if problem == "" {
		state.Data = data
		state.Bitmap = bitmap
		if state.Bitmap == nil {
			// The bytes are an image the daemon took and this window can not
			// draw: say so where the thumbnail would be.
			state.Problem = "This image can not be shown here."
		}
	}
	c.states[id] = state
}

// setBig keeps an image at the size it was opened in.
func (c *transcriptImages) setBig(id string, big *ui.Bitmap) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.states[id]
	state.Big = big
	c.states[id] = state
}

// forget drops the images of a session the window no longer shows, so a long
// conversation does not keep every picture of the day in memory.
func (c *transcriptImages) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.states = map[string]imageState{}
}

// imageStateOf answers what the window knows about one image of a message, and
// starts reading it when nothing is known yet.
func (m *Model) imageStateOf(sessionID, id string) imageState {
	if state := m.images.get(id); state.stamp() != "none" {
		return state
	}
	if !m.images.begin(id) {
		return m.images.get(id)
	}
	link := m.live.link
	if link == nil {
		m.images.finish(id, nil, nil, "This image is not stored without a daemon.")
		return m.images.get(id)
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		data, _, err := link.Attachment(ctx, sessionID, id)
		if err != nil {
			return func() {
				m.images.finish(id, nil, nil, "This image can not be loaded.")
				m.refresh()
			}
		}
		return func() {
			m.images.finish(id, data, decodeImage(data, transcriptThumbSide), "")
			m.refresh()
		}
	})
	return m.images.get(id)
}

// openMessageImage shows one image of a message at the size it is looked at.
func (m *Model) openMessageImage(sessionID, imageID string) {
	state := m.imageStateOf(sessionID, imageID)
	if state.Problem != "" || len(state.Data) == 0 {
		return
	}
	if state.Big == nil {
		m.images.setBig(imageID, decodeImage(state.Data, imagePreviewSide))
	}
	m.openedImage.Set(imageID)
	m.refresh()
}

// closeOpenedImage puts the opened image away.
func (m *Model) closeOpenedImage() {
	m.openedImage.Set("")
	m.refresh()
}

// openedImageState answers the image the window shows at full size, or nil
// while none is open.
func (m *Model) openedImageState() *imageState {
	id := m.openedImage.Get()
	if id == "" {
		return nil
	}
	state := m.images.get(id)
	if state.stamp() != "ready" {
		return nil
	}
	return &state
}

// messageThumbSize answers the size a thumbnail takes in the transcript, which
// keeps the ratio of the image inside a box of the same side.
func messageThumbSize(width, height int) (float32, float32) {
	if width <= 0 || height <= 0 {
		return transcriptThumbSide / 2, transcriptThumbSide / 2
	}
	ratio := float32(width) / float32(height)
	if ratio >= 1 {
		return transcriptThumbSide, float32(transcriptThumbSide) / ratio
	}
	return float32(transcriptThumbSide) * ratio, transcriptThumbSide
}

// imageKind names the kind of an image the way a person reads it.
func imageKind(mimeType string) string {
	switch mimeType {
	case "image/png":
		return "PNG image"
	case "image/jpeg":
		return "JPEG image"
	case "image/gif":
		return "GIF image"
	case "image/webp":
		return "WebP image"
	}
	return "Image"
}

// composerImagesView draws the images the composer holds, each a thumbnail
// with the button that takes it out again.
func (m *Model) composerImagesView() {
	ui.Dynamic(func() {
		// The revision is what the row follows: an image coming in or going
		// out builds the row again, while the field beside it keeps its text.
		m.composerImagesRev.Get()
		m.composerImagesRow()
	})
}

// composerImagesRow draws the thumbnails of the images the composer holds.
func (m *Model) composerImagesRow() {
	ui.Row().Label("Attached images").Style(
		s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Padding(2, 0),
	).Children(func() {
		for index, image := range m.composerImages {
			index := index
			image := image
			name := fmt.Sprintf("image %d of %d", index+1, len(m.composerImages))
			ui.Row().Style(
				s.Width(composerThumbSide+composerRemoveSize), s.Height(composerThumbSide),
				s.NoShrink(true), s.Radius(cornerControl), s.Overflow(s.Clip),
				s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			).Children(func() {
				ui.Row().Label("Attached "+image.Name).Style(
					s.Width(composerThumbSide), s.Height(composerThumbSide), s.Overflow(s.Clip),
				).Children(func() {
					if image.Bitmap == nil {
						ui.Text("Image").Style(m.uiText(10, s.TextColor(m.tok("textMuted"))))
						return
					}
					ui.Image(image.Bitmap).Style(s.Width(composerThumbSide), s.Height(composerThumbSide))
				})
				asButton(ui.Row()).Label("Remove "+name).Tooltip("Remove "+name).Style(
					s.Width(composerRemoveSize), s.Height(composerThumbSide), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				).OnClick(func() { m.removeComposerImage(index) }).Children(func() {
					if svg := iconSVG("close"); svg != nil {
						ui.Icon(svg).Style(s.Width(9), s.Height(9), s.NoShrink(true),
							s.TextColor(m.tok("textSecondary")))
					}
				})
			})
		}
	})
}

// composerNoticeView says why an image was not attached, and gives way while
// the composer holds none.
func (m *Model) composerNoticeView() {
	notice := m.composerNotice.Get()
	if notice == "" {
		return
	}
	ui.Text(notice).Style(m.uiText(12, s.Width(s.Fill), s.SingleLine(false),
		s.TextColor(m.tok("signalRed"))))
}

// composerDropHintView covers the composer while images are dragged over it,
// so it is clear where they will land.
func (m *Model) composerDropHintView() {
	ui.Row().Label("Drop images here").Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
		s.Align(s.Center), s.Justify(s.Center), s.Radius(cornerControl),
		s.Background(func() s.Color { return m.pal.Get().Token("bgElevated").Alpha(0.92) }),
		s.BorderWidth(1), s.BorderColor(func() s.Color { return m.pal.Get().Honey }),
	).Children(func() {
		ui.Text("Drop images to attach them").Style(
			m.uiText(13, s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary"))))
	})
}

// messageImagesView draws the images of one message as thumbnails that keep
// their ratio, each one opening at full size. An image that can not be read
// keeps a box of its own with the sentence that says why.
func (m *Model) messageImagesView(message stage.BotMessage) {
	ui.Row().Label("Images of the message").Style(
		s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Padding(4, 0, 2, 0),
	).Children(func() {
		for index, image := range message.Attachments {
			image := image
			state := m.imageStateOf(message.SessionID, image.ID)
			label := fmt.Sprintf("Image %d of %d", index+1, len(message.Attachments))
			kind := imageKind(image.MIMEType)
			switch {
			case state.Problem != "":
				ui.Row().Label(kind+". "+state.Problem).Style(
					s.Width(transcriptThumbSide/2), s.Height(transcriptThumbSide/2), s.NoShrink(true),
					s.Padding(8), s.Radius(cornerControl), s.Overflow(s.Clip),
					s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
				).Children(func() {
					ui.Text("Loading").Style(m.uiText(11, s.TextColor(m.tok("textMuted"))))
				})
			default:
				width, height := messageThumbSize(image.Width, image.Height)
				asButton(ui.Row()).Label(label).Tooltip("Open "+strings.ToLower(kind)).Style(
					s.Width(s.Length(width)), s.Height(s.Length(height)), s.NoShrink(true),
					s.Radius(cornerControl), s.Overflow(s.Clip), s.Cursor(s.CursorPointer),
					s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
				).OnClick(func() { m.openMessageImage(message.SessionID, image.ID) }).Children(func() {
					ui.Image(state.Bitmap).Style(s.Width(s.Length(width)), s.Height(s.Length(height)))
				})
			}
		}
	})
}

// openedImageView shows the image a thumbnail was opened from, over the whole
// conversation, with the button that puts it away again.
func (m *Model) openedImageView() {
	state := m.openedImageState()
	if state == nil {
		return
	}
	ui.Column().Label("Opened image").Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
		s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(20),
		s.Background(func() s.Color { return m.pal.Get().Token("bgCanvas").Alpha(0.94) }),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
			asButton(ui.Row()).Label("Close the image").Tooltip("Close the image").Style(
				s.Height(26), s.Padding(0, 10), s.Radius(cornerControl), s.Align(s.Center),
				s.Cursor(s.CursorPointer), s.Background(m.tok("bgSurface")),
			).OnClick(m.closeOpenedImage).Children(func() {
				ui.Text("Close").Style(m.uiText(12, s.TextColor(m.tok("textPrimary"))))
			})
		})
		ui.Row().Style(s.Grow(1), s.Width(s.Fill), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			if state.Big == nil {
				ui.Text("This image can not be shown at full size.").Style(
					m.uiText(12, s.TextColor(m.tok("textSecondary"))))
				return
			}
			ui.Image(state.Big).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	})
}

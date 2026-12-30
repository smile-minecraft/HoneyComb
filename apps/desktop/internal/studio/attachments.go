package studio

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// The sizes of the previews the window makes of an image.
const (
	// composerThumbSide is the side of a thumbnail in the composer.
	composerThumbSide = 40
	// composerRemoveSize is the side of the remove button of one of them.
	composerRemoveSize = 24
	// transcriptThumbSide bounds a thumbnail in the transcript, which keeps
	// the ratio of the image inside a box of that side.
	transcriptThumbSide = 180
	// imagePreviewSide bounds the image the window shows when a thumbnail is
	// opened.
	imagePreviewSide = 1600
)

// composerImage is one image the composer holds before its message is sent.
type composerImage struct {
	// ID names this entry while it is prepared in the background, so the answer
	// of the work finds the entry it belongs to and never another one.
	ID int
	// Name is what the person calls the image: the file it came from, or
	// "Pasted image".
	Name string
	// Data are the bytes the daemon receives, nil until they are prepared.
	Data []byte
	// Bitmap is the preview, nil for an image whose bytes nothing here draws.
	Bitmap *ui.Bitmap
	// Preparing is set while the image is read, shrunk and encoded off the main
	// thread. A message is not sent while one of its images is still preparing,
	// so a picture can neither be lost nor be sent twice.
	Preparing bool
}

// imageSource is one image coming into the composer, from a file, a drop or
// the clipboard. A file is named by its path and read in the background; a
// paste arrives as bytes.
type imageSource struct {
	Name string
	Path string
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

// attachImages takes the images a person picked, dropped or pasted into the
// composer of the conversation that is open, and answers the sentence that says
// why the batch was not taken: empty when it was. Nothing is sent; the images
// wait in the composer.
//
// Only the count of a batch is checked here. What an image weighs is known once
// it is read, shrunk and encoded, which happens off the main thread so that a
// screenshot never stops the window: every image shows at once, as a box that
// fills in when it is ready.
func (m *Model) attachImages(sources []imageSource) string {
	return m.attachImagesTo(m.composerSession(), sources)
}

// attachImagesTo takes the images into the composer of one session, whether or
// not it is the one on screen. A message that failed hands its images back to
// the conversation it was written for, never to another one.
func (m *Model) attachImagesTo(sessionID string, sources []imageSource) string {
	if len(m.composerImagesOf(sessionID))+len(sources) > maxComposerImages {
		return fmt.Sprintf("A message carries at most %d images.", maxComposerImages)
	}
	m.holdImages(sessionID, sources)
	return ""
}

// holdImages puts images into the composer of one session and prepares them.
func (m *Model) holdImages(sessionID string, sources []imageSource) {
	if len(sources) == 0 {
		return
	}
	held := m.composerImagesOf(sessionID)
	slots := make([]composerImage, 0, len(sources))
	ids := make([]int, 0, len(sources))
	for _, source := range sources {
		id := m.nextComposerImageID()
		slots = append(slots, composerImage{ID: id, Name: source.Name, Preparing: true})
		ids = append(ids, id)
	}
	m.setComposerImagesOf(sessionID, append(append([]composerImage(nil), held...), slots...))
	if sessionID == m.composerSession() {
		m.composerNotice.Set("")
		m.refresh()
	}
	for index, source := range sources {
		m.prepareComposerImage(sessionID, ids[index], source)
	}
}

// prepareComposerImage reads, shrinks, encodes and previews one image off the
// main thread, and puts the answer back into the entry it belongs to.
func (m *Model) prepareComposerImage(sessionID string, id int, source imageSource) {
	m.async(func() func() {
		data, problem := prepareImage(source)
		var bitmap *ui.Bitmap
		if problem == "" {
			bitmap = decodeImage(data, composerThumbSide)
		}
		return func() { m.applyComposerImage(sessionID, id, data, bitmap, problem) }
	})
}

// applyComposerImage fills in one prepared image, or says why it stayed out. An
// entry the person removed while it was being prepared is gone, and the answer
// of the work is dropped with it: a removed image never comes back and never
// counts twice.
func (m *Model) applyComposerImage(sessionID string, id int, data []byte, bitmap *ui.Bitmap, problem string) {
	// The conversation it was chosen in may have got its session meanwhile,
	// and its images went along.
	for composer, images := range m.composerImages {
		if slices.ContainsFunc(images, func(image composerImage) bool { return image.ID == id }) {
			sessionID = composer
		}
	}
	held := m.composerImagesOf(sessionID)
	index := -1
	for i, image := range held {
		if image.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	if problem == "" {
		if total := composerBytesExcept(held, index) + len(data); total > maxComposerTotalBytes {
			problem = fmt.Sprintf("The images of one message can take at most %s together.", humanSize(maxComposerTotalBytes))
		}
	}
	var next []composerImage
	if problem != "" {
		next = make([]composerImage, 0, len(held)-1)
		next = append(next, held[:index]...)
		next = append(next, held[index+1:]...)
	} else {
		next = append([]composerImage(nil), held...)
		next[index].Data, next[index].Bitmap, next[index].Preparing = data, bitmap, false
	}
	m.setComposerImagesOf(sessionID, next)
	if sessionID != m.composerSession() {
		return
	}
	if problem != "" {
		m.composerNotice.Set(problem)
	}
	m.refresh()
}

// composerBytesExcept sums the bytes of the images of one list, leaving one out.
func composerBytesExcept(images []composerImage, skip int) int {
	total := 0
	for index, image := range images {
		if index == skip {
			continue
		}
		total += len(image.Data)
	}
	return total
}

// attachableImageExtensions are the extensions the file dialog offers and the
// composer attaches as pictures.
var attachableImageExtensions = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
}

// namesAnImage reports whether a path names a file the composer attaches as a
// picture. The name is only what the person handed over: the file is still
// read for what it holds, and one that turns out not to be an image says so
// instead of being taken for half a picture.
func namesAnImage(path string) bool {
	return attachableImageExtensions[strings.ToLower(filepath.Ext(path))]
}

// isAFile reports whether a path names something that is there and is not a
// folder.
func isAFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// composerPathOf names a file the way the composer writes it down: relative to
// the folder of the project when the file is inside it, and as it is when the
// file lies somewhere else.
func composerPathOf(root, path string) string {
	clean := filepath.Clean(path)
	if root == "" {
		return clean
	}
	rel, err := filepath.Rel(filepath.Clean(root), clean)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return clean
	}
	return rel
}

// attachFiles takes the files a drop and the file dialog hand over, the way a
// person points a conversation at what is on their desktop: an image goes in as
// a picture, and a file that is not one puts its path into the draft. What an
// image holds is read in the background: a folder, a file that is an image in
// name only, or one far over every limit says so in one sentence instead of
// being taken for half a picture.
func (m *Model) attachFiles(paths []string) {
	sources := make([]imageSource, 0, len(paths))
	pointed := make([]string, 0, len(paths))
	for _, path := range paths {
		if path != "" && !namesAnImage(path) && isAFile(path) {
			pointed = append(pointed, composerPathOf(m.ws.root, path))
			continue
		}
		sources = append(sources, imageSource{Name: filepath.Base(path), Path: path})
	}
	if len(pointed) > 0 {
		m.pointComposerAt(pointed)
	}
	if len(sources) > 0 {
		if problem := m.attachImages(sources); problem != "" {
			m.composerNotice.Set(problem)
			m.refresh()
		}
		return
	}
	// Nothing came in as a picture, so the sentence of an image that stayed out
	// before no longer speaks for what was just handed over.
	if m.composerNotice.Peek() != "" {
		m.composerNotice.Set("")
		m.refresh()
	}
}

// pointComposerAt writes paths into the draft of the composer, keeping what was
// typed there and keeping the paths apart with a space.
func (m *Model) pointComposerAt(paths []string) {
	addition := strings.Join(paths, " ")
	trimmed := strings.TrimRight(m.composerDraft.Peek(), " \t")
	switch {
	case trimmed == "":
		m.setComposerDraft(addition)
	case strings.HasSuffix(trimmed, "\n"):
		m.setComposerDraft(trimmed + addition)
	default:
		m.setComposerDraft(trimmed + " " + addition)
	}
	m.composerNotice.Set("")
	m.refresh()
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
				m.composerNotice.Set(m.tf("The images could not be picked: %s", reason(err)))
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

// removeComposerImage takes one image out of the composer of the conversation
// on screen. An image that is still being prepared goes with its answer: the
// work finds no entry of its name and drops what it prepared, so a picture that
// was taken out never comes back.
func (m *Model) removeComposerImage(index int) {
	sessionID := m.composerSession()
	held := m.composerImagesOf(sessionID)
	if index < 0 || index >= len(held) {
		return
	}
	kept := append([]composerImage(nil), held[:index]...)
	kept = append(kept, held[index+1:]...)
	m.setComposerImagesOf(sessionID, kept)
	m.composerNotice.Set("")
	m.refresh()
}

// composerSession names the conversation the composer writes to.
func (m *Model) composerSession() string {
	if id := m.shell.Sidebar().SelectedID(); id != "" {
		return id
	}
	return m.newConversationHere().composer()
}

// moveComposerImages hands the images waiting in one composer to another one,
// when the conversation they were chosen in gets its session.
func (m *Model) moveComposerImages(from, to string) {
	images := m.composerImagesOf(from)
	if from == to || len(images) == 0 {
		return
	}
	m.setComposerImagesOf(from, nil)
	m.setComposerImagesOf(to, append(slices.Clone(m.composerImagesOf(to)), images...))
}

// composerImagesOf answers the images the composer holds for one conversation.
// The images belong to the session they were chosen in: another conversation
// never shows them and never sends them.
func (m *Model) composerImagesOf(sessionID string) []composerImage {
	return m.composerImages[sessionID]
}

// setComposerImagesOf replaces the images of one conversation's composer and
// tells the views that show them to build again.
func (m *Model) setComposerImagesOf(sessionID string, images []composerImage) {
	if m.composerImages == nil {
		m.composerImages = map[string][]composerImage{}
	}
	if len(images) == 0 {
		delete(m.composerImages, sessionID)
	} else {
		m.composerImages[sessionID] = images
	}
	m.bumpComposerImages()
}

// setComposerImages replaces the images of the open conversation's composer.
func (m *Model) setComposerImages(images []composerImage) {
	m.setComposerImagesOf(m.composerSession(), images)
}

// bumpComposerImages tells every view that shows the images of the composer to
// build them again.
func (m *Model) bumpComposerImages() {
	if m.composerImagesRev != nil {
		m.composerImagesRev.Set(m.composerImagesRev.Peek() + 1)
	}
}

// nextComposerImageID names the next entry the composer adds, so the answer of
// the work that prepares it finds the entry it belongs to.
func (m *Model) nextComposerImageID() int {
	m.composerNextImageID++
	return m.composerNextImageID
}

// composerHasImages reports whether the composer of the open conversation
// holds an image, ready or still being prepared.
func (m *Model) composerHasImages() bool {
	return len(m.composerImagesOf(m.composerSession())) > 0
}

// composerPreparing reports whether an image of the open conversation is still
// being read, shrunk or encoded.
func (m *Model) composerPreparing() bool {
	for _, image := range m.composerImagesOf(m.composerSession()) {
		if image.Preparing {
			return true
		}
	}
	return false
}

// composerImageBytes answers the bytes of the images the composer holds: what
// a message sends travels with the message.
func (m *Model) composerImageBytes() [][]byte {
	held := m.composerImagesOf(m.composerSession())
	if len(held) == 0 {
		return nil
	}
	data := make([][]byte, 0, len(held))
	for _, image := range held {
		data = append(data, image.Data)
	}
	return data
}

// restoreImages puts images a failed send handed back into the composer of the
// conversation on screen, so a message that could not go out is not lost
// either.
func (m *Model) restoreImages(images [][]byte) {
	m.restoreImagesTo(m.composerSession(), images)
}

// restoreImagesTo hands the images of a message that failed back to the
// conversation it was written for. A person who moved to another conversation
// meanwhile finds them again where the message was, and never in the composer
// of somebody else's conversation.
func (m *Model) restoreImagesTo(sessionID string, images [][]byte) {
	if len(images) == 0 {
		return
	}
	sources := make([]imageSource, 0, len(images))
	for _, data := range images {
		sources = append(sources, imageSource{Name: "Image", Data: data})
	}
	// Images handed back are never turned away for being too many beside the
	// ones chosen meanwhile: the person decides which of them stay.
	m.holdImages(sessionID, sources)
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
	mu       sync.Mutex
	states   map[string]imageState
	lightbox *lightboxImage
}

func (c *transcriptImages) setLightbox(img lightboxImage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	copied := img
	c.lightbox = &copied
}

func (c *transcriptImages) getLightbox() *lightboxImage {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lightbox == nil {
		return nil
	}
	copied := *c.lightbox
	return &copied
}

func (c *transcriptImages) setLightboxZoom(zoom lightboxZoom) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lightbox != nil {
		c.lightbox.Zoom = zoom
	}
}

func (c *transcriptImages) clearLightbox() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lightbox = nil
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
	c.lightbox = nil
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
	big := state.Big
	if big == nil {
		big = decodeImage(state.Data, imagePreviewSide)
		m.images.setBig(imageID, big)
	}
	w, h, _ := imageSize(state.Data)
	if (w <= 0 || h <= 0) && big != nil {
		w, h = big.Size()
	}
	m.openImageLightbox(lightboxImage{
		ID:        imageID,
		Name:      imageKind(imageMIME(state.Data)),
		Width:     w,
		Height:    h,
		Bytes:     len(state.Data),
		Bitmap:    big,
		FocusBack: true,
	})
}

// closeOpenedImage puts the opened image away.
func (m *Model) closeOpenedImage() {
	m.closeImageLightbox()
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

// composerImagesRow draws the thumbnails of the images the composer holds. An
// image that is still being prepared keeps its box, says so, and can be taken
// out like any other.
func (m *Model) composerImagesRow() {
	held := m.composerImagesOf(m.composerSession())
	ui.Row().Label("Attached images").Style(
		s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Padding(4, 0),
	).Children(func() {
		for index, image := range held {
			index := index
			image := image
			name := fmt.Sprintf("image %d of %d", index+1, len(held))
			ui.Row().Style(
				s.Width(composerThumbSide+composerRemoveSize), s.Height(composerThumbSide),
				s.NoShrink(true), s.Radius(cornerControl), s.Overflow(s.Clip),
				s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			).Children(func() {
				thumb := ui.Row().Label("Attached "+image.Name).Style(
					s.Width(composerThumbSide), s.Height(composerThumbSide), s.Overflow(s.Clip),
					s.Align(s.Center), s.Justify(s.Center),
				)
				if !image.Preparing && len(image.Data) > 0 {
					thumb = asButton(thumb).Tooltip(func() string { return m.tf("Preview %s", image.Name) }).Style(s.Cursor(s.CursorPointer)).
						OnClick(func() { m.openComposerImage(image) })
				}
				thumb.Children(func() {
					if image.Preparing {
						ui.Text(m.tDyn("Preparing")).Style(m.uiText(10, s.TextColor(m.tok("textMuted"))))
						return
					}
					if image.Bitmap == nil {
						ui.Text(m.tDyn("Image")).Style(m.uiText(10, s.TextColor(m.tok("textMuted"))))
						return
					}
					ui.Image(image.Bitmap).Style(s.Width(composerThumbSide), s.Height(composerThumbSide))
				})
				asButton(ui.Row()).Label("Remove "+name).Tooltip(func() string { return m.tf("Remove %s", name) }).Style(
					s.Width(composerRemoveSize), s.Height(composerThumbSide), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
				).OnClick(func() { m.removeComposerImage(index) }).Children(func() {
					if svg := iconSVG("close"); svg != nil {
						ui.Image(svg).Style(s.Width(13), s.Height(13), s.NoShrink(true))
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
		ui.Text(m.tDyn("Drop images to attach them")).Style(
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
				// The image can not be shown, and the box says why: the reason
				// stands where the picture would be.
				ui.Row().Label(kind+". "+state.Problem).Style(
					s.Width(transcriptThumbSide/2), s.Height(transcriptThumbSide/2), s.NoShrink(true),
					s.Padding(8), s.Radius(cornerControl), s.Overflow(s.Clip),
					s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
				).Children(func() {
					ui.Text(state.Problem).Style(m.uiText(11, s.TextColor(m.tok("textSecondary"))))
				})
			case state.Bitmap == nil:
				// Still being read: the box keeps its place and says so rather
				// than drawing an image it does not have.
				ui.Row().Label(label+". Loading").Style(
					s.Width(transcriptThumbSide/2), s.Height(transcriptThumbSide/2), s.NoShrink(true),
					s.Padding(8), s.Radius(cornerControl), s.Overflow(s.Clip),
					s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
				).Children(func() {
					ui.Text(m.tDyn("Loading the image")).Style(m.uiText(11, s.TextColor(m.tok("textMuted"))))
				})
			default:
				width, height := messageThumbSize(image.Width, image.Height)
				asButton(ui.Row()).Label(label).Tooltip(func() string { return m.tf("Open %s", strings.ToLower(kind)) }).Style(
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

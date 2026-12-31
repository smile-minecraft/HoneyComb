package studio

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	xdraw "golang.org/x/image/draw"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// The avatar the person using the window picks for themselves is one square PNG
// kept inside their own settings folder, beside the settings file and the
// language packs. The picture they pick is only ever read once: what the window
// keeps is the crop, so moving or deleting that picture changes nothing.
const (
	// userAvatarSide is the width and the height of the stored avatar.
	userAvatarSide = 256
	// userAvatarFolder is the folder inside the Studio settings directory that
	// holds the avatar.
	userAvatarFolder = "avatars"
	// userAvatarFile is the name of the stored avatar inside that folder.
	userAvatarFile = "user-avatar.png"
	// userAvatarRef is the reference the settings file records, relative to the
	// settings file itself.
	userAvatarRef = userAvatarFolder + "/" + userAvatarFile
	// maxUserAvatarSourceBytes bounds the picture file an avatar is cut out of. A
	// picture far over every limit is refused from its size alone, without being
	// read at all.
	maxUserAvatarSourceBytes = 20 << 20
	// maxUserAvatarPixels bounds width times height before the picture is
	// decoded, so a small file that claims to be enormous costs nothing to
	// refuse.
	maxUserAvatarPixels = 24 << 20
	// defaultUserAvatarName names the person behind an avatar nothing named, and
	// its first letter is the default letter plate.
	defaultUserAvatarName = "You"
)

// avatarProblem is why an avatar could not be kept, carried as the catalog key
// that says it instead of as a sentence of its own, so the window words it in
// the language the person reading it chose.
type avatarProblem struct {
	// Key is the English catalog key of the reason.
	Key string
	// Args fill the format verbs of the key.
	Args []any
}

// newAvatarProblem records one reason the catalog knows, with the values its
// format verbs ask for.
func newAvatarProblem(key string, args ...any) *avatarProblem {
	return &avatarProblem{Key: key, Args: args}
}

// Error words the reason in English, which is what a log and a test read.
func (p *avatarProblem) Error() string {
	if len(p.Args) == 0 {
		return p.Key
	}
	return fmt.Sprintf(p.Key, p.Args...)
}

// avatarReason words one avatar error for the user: a reason the catalog knows
// is said in the language in use, anything else keeps the words it came with.
func (m *Model) avatarReason(err error) string {
	var problem *avatarProblem
	if errors.As(err, &problem) {
		return startSentence(m.tf(problem.Key, problem.Args...))
	}
	return sentence(err)
}

// userAvatarCache holds the round bitmap of the avatar the window last painted,
// so a transcript of a hundred messages decodes the picture once. The avatar
// revision of the appearance settings says when the file is another one.
type userAvatarCache struct {
	mu       sync.Mutex
	revision uint64
	path     string
	loaded   bool
	bitmap   *ui.Bitmap
}

// reset forgets the decoded avatar, so the next paint reads the file again.
func (c *userAvatarCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loaded, c.revision, c.path, c.bitmap = false, 0, "", nil
}

// userAvatarPath is the file the avatar of this window lives in: inside the
// Studio settings folder, so it travels with the settings file. A window whose
// settings live in memory only answers an empty path and keeps no avatar.
func (m *Model) userAvatarPath() string {
	return app.UserAvatarPath(m.shell.ConfigPath(), userAvatarRef)
}

// userAvatarFile is the file the stored avatar reference names, empty while the
// person using the window has no avatar.
func (m *Model) userAvatarFile() string {
	return app.UserAvatarPath(m.shell.ConfigPath(), m.shell.Settings().UserAvatar())
}

// avatarSection draws the profile avatar of the settings Appearance page: the
// round preview of what the window shows beside the messages, the button that
// picks a new picture and the one that goes back to the default letter plate.
func (m *Model) avatarSection() {
	m.settingsHeading("Profile")
	m.settingsCard("Your avatar", func() {
		ui.Dynamic(func() {
			stored := m.read().Settings().UserAvatar()
			ui.Row().Style(s.Gap(14), s.Align(s.Center)).Children(func() {
				m.userAvatarView(userAvatarPreviewSide, defaultUserAvatarName, "Avatar preview", "Default avatar preview")
				ui.Column().Style(s.Gap(8), s.Grow(1), s.MinWidth(0), s.Align(s.Start)).Children(func() {
					ui.Text(m.tDyn("Shown beside every message you send.")).Style(
						m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")),
					)
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
						m.textButton(m.t("Choose avatar"), never, func() { m.chooseUserAvatar() })
						if stored != "" {
							m.textButton(m.t("Reset to default"), never, func() { m.resetUserAvatar() })
						}
					})
				})
			})
			if notice := m.avatarNotice.Get(); notice != "" {
				ui.Text(notice).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
			}
		})
	})
}

// userAvatarView paints the round picture of the person using the window at the
// requested size, falling back to the letter plate while they have no avatar.
// The picture and the plate carry their own labels, so a reader of the window
// can tell which of the two they are looking at.
func (m *Model) userAvatarView(size float32, name, pictureLabel, letterLabel string) {
	if bitmap := m.userAvatarBitmap(); bitmap != nil {
		ui.Image(bitmap).Label(pictureLabel).Style(s.Width(size), s.Height(size), s.NoShrink(true))
		return
	}
	m.userAvatarLetterView(size, name, letterLabel)
}

// userAvatarLetterView draws the default avatar: the first letter of the name
// inside a round plate in the palette of the active theme.
func (m *Model) userAvatarLetterView(size float32, name, label string) {
	letter := initials(strings.TrimSpace(name))
	if letter == "" {
		letter = initials(defaultUserAvatarName)
	}
	ui.Row().Label(label).Style(
		s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(m.tok("bgActive")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
	).Children(func() {
		ui.Text(letter).Style(
			m.uiText(size*0.4, s.FontWeight(s.Semibold), s.SingleLine(true), s.NoWrap(true)),
			s.TextColor(m.tok("textSecondary")),
		)
	})
}

// userAvatarBitmap returns the round bitmap of the stored avatar, and nil while
// there is none: no avatar chosen, a file that is gone, or a picture nothing
// here can read. The answer is kept for the avatar revision it was read at, so
// a repaint that changed nothing decodes nothing.
func (m *Model) userAvatarBitmap() *ui.Bitmap {
	update := m.appearance()
	path := m.userAvatarFile()
	if path == "" {
		return nil
	}
	cache := &m.avatar
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.loaded && cache.revision == update.UserAvatarRevision && cache.path == path {
		return cache.bitmap
	}
	cache.loaded, cache.revision, cache.path = true, update.UserAvatarRevision, path
	cache.bitmap = readUserAvatarBitmap(path)
	return cache.bitmap
}

// readUserAvatarBitmap decodes one stored avatar into the round bitmap the
// window paints. A file that can not be read answers nil, which is what the
// default letter plate stands in for.
func readUserAvatarBitmap(path string) *ui.Bitmap {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil
	}
	picture, err := decodeOriented(data)
	if err != nil {
		return nil
	}
	return ui.NewBitmap(roundAvatar(picture))
}

// chooseUserAvatar asks for one picture through the file dialog the composer's
// images come from, cuts it into the avatar and keeps the crop in the settings
// folder. The picture is read and cut off the main thread, so a large
// photograph never holds the window still, and the window is only touched again
// once the frame the cutter answers with is on it.
func (m *Model) chooseUserAvatar() {
	pick := m.pickImages
	if pick == nil {
		pick = nativeImageDialog
	}
	m.async(func() func() {
		paths, err := pick()
		switch {
		case err != nil:
			return func() {
				m.avatarNotice.Set(m.tf("The picture could not be picked: %s", m.avatarReason(err)))
				m.refresh()
			}
		case len(paths) == 0:
			// A dialog the person closed without picking leaves the avatar as
			// it was.
			return nil
		}
		cropped, problem := userAvatarCrop(paths[0])
		return func() {
			m.avatarNotice.Set(m.applyUserAvatar(cropped, problem))
			m.refresh()
		}
	})
}

// userAvatarCrop reads one picture file and cuts it into the avatar the window
// keeps. It answers why the picture is not an avatar now, or nil when it is
// one, and reads nothing of the window, so it can run off the main thread. The
// reason is handed back as an error rather than as a sentence so the window can
// word it in the language in use.
func userAvatarCrop(source string) ([]byte, error) {
	data, err := readUserAvatarSource(source)
	if err != nil {
		return nil, err
	}
	cropped, err := cropUserAvatar(data)
	if err != nil {
		return nil, err
	}
	return cropped, nil
}

// applyUserAvatar writes one cropped avatar into the settings folder and
// records it in the settings. It answers the sentence that says why the picture
// is not an avatar now, empty when it is one.
func (m *Model) applyUserAvatar(cropped []byte, problem error) string {
	if problem != nil {
		return m.avatarReason(problem)
	}
	path := m.userAvatarPath()
	if path == "" {
		return m.t("This window keeps its settings in memory, so it has nowhere to keep an avatar.")
	}
	if err := writeUserAvatarFile(path, cropped); err != nil {
		return m.avatarReason(err)
	}
	m.avatar.reset()
	m.act(func() error {
		_, err := m.shell.SetUserAvatar(userAvatarRef)
		return err
	})
	return ""
}

// resetUserAvatar removes the stored avatar and falls back to the default
// letter plate, so the person using the window can go back to it at any time.
func (m *Model) resetUserAvatar() {
	path := m.userAvatarFile()
	if path == "" {
		m.avatar.reset()
		m.act(func() error {
			_, err := m.shell.SetUserAvatar("")
			return err
		})
		m.avatarNotice.Set("")
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.avatarNotice.Set(m.tf("The avatar could not be removed: %s", m.avatarReason(err)))
		m.refresh()
		return
	}
	m.avatar.reset()
	m.avatarNotice.Set("")
	m.act(func() error {
		_, err := m.shell.SetUserAvatar("")
		return err
	})
}

// readUserAvatarSource reads one picture file a person chose as their avatar,
// bounded by the size one source picture may have so a file that is not a
// picture at all is never swallowed whole.
func readUserAvatarSource(path string) ([]byte, error) {
	name := filepath.Base(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, newAvatarProblem("%s can not be read", name)
	}
	if info.IsDir() {
		return nil, newAvatarProblem("%s is a folder, not a picture", name)
	}
	if info.Size() > maxUserAvatarSourceBytes {
		return nil, newAvatarProblem("%s is %s, and a picture an avatar is cut from can be at most %s",
			name, humanSize(int(info.Size())), humanSize(maxUserAvatarSourceBytes))
	}
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, newAvatarProblem("%s can not be read", name)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxUserAvatarSourceBytes+1))
	if err != nil {
		return nil, newAvatarProblem("%s can not be read", name)
	}
	if len(data) > maxUserAvatarSourceBytes {
		return nil, newAvatarProblem("%s is larger than %s, the most a picture an avatar is cut from can be",
			name, humanSize(maxUserAvatarSourceBytes))
	}
	return data, nil
}

// writeUserAvatarFile writes one cropped avatar into the settings folder, and
// publishes it by replacing the old file atomically, so a window reading the
// avatar never sees half a picture.
func writeUserAvatarFile(path string, data []byte) error {
	clean := filepath.Clean(path)
	dir := filepath.Dir(clean)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return newAvatarProblem("the avatar folder can not be created: %s", err.Error())
	}
	temp, err := os.CreateTemp(dir, ".honeycomb-avatar-*.png")
	if err != nil {
		return newAvatarProblem("the avatar can not be written: %s", err.Error())
	}
	name := temp.Name()
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		_ = os.Remove(name)
		return newAvatarProblem("the avatar can not be written: %s", err.Error())
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(name)
		return newAvatarProblem("the avatar can not be written: %s", err.Error())
	}
	if err := os.Rename(name, clean); err != nil {
		_ = os.Remove(name)
		return newAvatarProblem("the avatar can not be replaced: %s", err.Error())
	}
	return nil
}

// cropUserAvatar cuts one picture into the square avatar the window keeps. The
// format is read from the bytes first, then the picture is turned the way its
// EXIF orientation says, the middle of it cropped to a square and scaled to the
// avatar side. The answer is PNG bytes, so the avatar never depends on the file
// it was cut from again.
func cropUserAvatar(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, newAvatarProblem("the picture is empty")
	}
	if imageMIME(data) == "" {
		return nil, newAvatarProblem("only PNG, JPEG, GIF and WebP pictures can be an avatar")
	}
	width, height, ok := imageSize(data)
	if !ok {
		return nil, newAvatarProblem("the picture can not be read as an image")
	}
	if width*height > maxUserAvatarPixels {
		return nil, newAvatarProblem("the picture is %dx%d pixels, and an avatar is cut from at most %d megapixels",
			width, height, maxUserAvatarPixels>>20)
	}
	picture, err := decodeOriented(data)
	if err != nil {
		return nil, newAvatarProblem("the picture can not be decoded")
	}
	return encodeImage(scaleToSide(centerSquare(picture), userAvatarSide), formatPNG)
}

// centerSquare crops the middle of a picture to a square, which is what a round
// avatar is cut from. Nothing is stretched: the shorter side decides the square,
// so a portrait keeps the middle of a face and a landscape its centre.
func centerSquare(picture image.Image) image.Image {
	bounds := picture.Bounds()
	side := min(bounds.Dx(), bounds.Dy())
	if side <= 0 {
		return picture
	}
	if bounds.Dx() == side && bounds.Dy() == side {
		return picture
	}
	square := image.NewRGBA(image.Rect(0, 0, side, side))
	at := image.Point{
		X: bounds.Min.X + (bounds.Dx()-side)/2,
		Y: bounds.Min.Y + (bounds.Dy()-side)/2,
	}
	draw.Draw(square, square.Bounds(), picture, at, draw.Src)
	return square
}

// scaleToSide scales a square picture to one side, enlarging a picture smaller
// than the avatar too, so every stored avatar is the same size.
func scaleToSide(picture image.Image, side int) image.Image {
	bounds := picture.Bounds()
	if bounds.Dx() == side && bounds.Dy() == side {
		return picture
	}
	scaled := image.NewRGBA(image.Rect(0, 0, side, side))
	xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), picture, bounds, draw.Src, nil)
	return scaled
}

// roundAvatar clears the corners outside the circle a square avatar is painted
// in, so the picture reads as a round portrait on every surface behind it.
func roundAvatar(picture image.Image) *image.RGBA {
	bounds := picture.Bounds()
	side := min(bounds.Dx(), bounds.Dy())
	if side <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	round := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.Draw(round, round.Bounds(), picture, bounds.Min, draw.Src)
	center := float64(side-1) / 2
	radius := float64(side) / 2
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			dx, dy := float64(x)-center, float64(y)-center
			if dx*dx+dy*dy > radius*radius {
				round.SetRGBA(x, y, color.RGBA{})
			}
		}
	}
	return round
}

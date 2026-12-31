package studio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// avatarTestPalette is the three colours the test pictures are painted with, so
// a crop can be told from the picture it was cut out of.
var (
	avatarTestRed   = color.RGBA{R: 220, G: 30, B: 30, A: 0xff}
	avatarTestGreen = color.RGBA{R: 30, G: 200, B: 30, A: 0xff}
	avatarTestBlue  = color.RGBA{R: 30, G: 30, B: 220, A: 0xff}
)

// avatarTestBands paints a picture of three vertical bands: a red one, a green
// one and a blue one. The middle band is exactly the square an avatar is cut
// from, so an avatar of this picture is green all over and a stretched one is
// not.
func avatarTestBands(width, height int) *image.RGBA {
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	third := width / 3
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			switch {
			case x < third:
				picture.SetRGBA(x, y, avatarTestRed)
			case x < 2*third:
				picture.SetRGBA(x, y, avatarTestGreen)
			default:
				picture.SetRGBA(x, y, avatarTestBlue)
			}
		}
	}
	return picture
}

// avatarTestPNG encodes one picture as PNG bytes.
func avatarTestPNG(t *testing.T, picture image.Image) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, picture); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return out.Bytes()
}

// avatarTestFile writes one picture to a file and answers its path, the way the
// file dialog hands one over.
func avatarTestFile(t *testing.T, name string, picture image.Image) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, avatarTestPNG(t, picture), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
	return path
}

// avatarTestPixels decodes an avatar and answers it as the picture the window
// would paint.
func avatarTestPixels(t *testing.T, data []byte) image.Image {
	t.Helper()
	picture, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("the avatar must be a PNG: %v", err)
	}
	return picture
}

// avatarTestCloser reports whether one pixel is nearer a colour than any other
// of the test palette.
func avatarTestIsColour(picture image.Image, x, y int, want color.RGBA) bool {
	red, green, blue, _ := picture.At(x, y).RGBA()
	got := color.RGBA{R: uint8(red >> 8), G: uint8(green >> 8), B: uint8(blue >> 8), A: 0xff}
	distance := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	return distance(got.R, want.R)+distance(got.G, want.G)+distance(got.B, want.B) < 120
}

// TestUserAvatarCropCutsTheMiddleOfAPictureIntoASquare proves the crop keeps
// the middle of the picture as a square and scales it to the avatar side, so a
// wide picture arrives as a round portrait instead of being squeezed.
func TestUserAvatarCropCutsTheMiddleOfAPictureIntoASquare(t *testing.T) {
	wide := avatarTestPNG(t, avatarTestBands(300, 100))
	cropped, err := cropUserAvatar(wide)
	if err != nil {
		t.Fatalf("cropUserAvatar failed: %v", err)
	}
	if kind := imageMIME(cropped); kind != formatPNG {
		t.Fatalf("the avatar is %q, want PNG", kind)
	}
	picture := avatarTestPixels(t, cropped)
	if got := picture.Bounds().Size(); got.X != userAvatarSide || got.Y != userAvatarSide {
		t.Fatalf("the avatar is %dx%d, want %dx%d", got.X, got.Y, userAvatarSide, userAvatarSide)
	}
	for _, x := range []int{20, userAvatarSide / 2, userAvatarSide - 20} {
		if !avatarTestIsColour(picture, x, userAvatarSide/2, avatarTestGreen) {
			t.Errorf("the avatar at x=%d is %v, want the green band the middle of the picture is", x, picture.At(x, userAvatarSide/2))
		}
	}

	// A picture smaller than the avatar is enlarged, so every stored avatar is
	// the same size.
	small, err := cropUserAvatar(avatarTestPNG(t, avatarTestBands(30, 10)))
	if err != nil {
		t.Fatalf("cropUserAvatar of a small picture failed: %v", err)
	}
	if got := avatarTestPixels(t, small).Bounds().Size(); got.X != userAvatarSide || got.Y != userAvatarSide {
		t.Fatalf("a small picture arrived as %dx%d, want %dx%d", got.X, got.Y, userAvatarSide, userAvatarSide)
	}
}

// TestUserAvatarCropTurnsThePictureTheWayItsExifSays proves the EXIF
// orientation of a phone photograph is applied before the crop, because the
// avatar is re-encoded and the EXIF block that carried it is gone after that.
func TestUserAvatarCropTurnsThePictureTheWayItsExifSays(t *testing.T) {
	// The picture is 30x10 with the right half of its middle band red, so a
	// picture that was turned a quarter clockwise has the red on its right
	// while one that was not has it on top.
	picture := avatarTestBands(30, 10)
	for y := 0; y < 5; y++ {
		for x := 10; x < 20; x++ {
			picture.SetRGBA(x, y, avatarTestRed)
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, picture, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	turned := withExifOrientation(t, encoded.Bytes(), 6)
	cropped, err := cropUserAvatar(turned)
	if err != nil {
		t.Fatalf("cropUserAvatar of an EXIF photograph failed: %v", err)
	}
	avatar := avatarTestPixels(t, cropped)
	if got := avatar.Bounds().Size(); got.X != userAvatarSide || got.Y != userAvatarSide {
		t.Fatalf("the avatar is %dx%d, want %dx%d", got.X, got.Y, userAvatarSide, userAvatarSide)
	}
	if !avatarTestIsColour(avatar, userAvatarSide-40, userAvatarSide/2, avatarTestRed) {
		t.Errorf("the right of the avatar is %v, want the red the orientation turns there", avatar.At(userAvatarSide-40, userAvatarSide/2))
	}
	if !avatarTestIsColour(avatar, 40, userAvatarSide/2, avatarTestGreen) {
		t.Errorf("the left of the avatar is %v, want green", avatar.At(40, userAvatarSide/2))
	}
}

// avatarTestOversizedPNG claims an enormous picture from its header alone, the
// way a small file that is not the picture it says it is does.
func avatarTestOversizedPNG(t *testing.T, width, height uint32) []byte {
	t.Helper()
	out := new(bytes.Buffer)
	out.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	header := new(bytes.Buffer)
	_ = binary.Write(header, binary.BigEndian, width)
	_ = binary.Write(header, binary.BigEndian, height)
	header.Write([]byte{8, 6, 0, 0, 0})
	writePNGChunk(out, "IHDR", header.Bytes())
	writePNGChunk(out, "IEND", nil)
	return out.Bytes()
}

// writePNGChunk appends one PNG chunk with the CRC the format asks for.
func writePNGChunk(out *bytes.Buffer, kind string, payload []byte) {
	_ = binary.Write(out, binary.BigEndian, uint32(len(payload)))
	body := append([]byte(kind), payload...)
	out.Write(body)
	_ = binary.Write(out, binary.BigEndian, crc32.ChecksumIEEE(body))
}

// TestUserAvatarCropRefusesWhatIsNotASmallPicture proves a file that is not a
// picture, and a picture far over the limits, never becomes an avatar.
func TestUserAvatarCropRefusesWhatIsNotASmallPicture(t *testing.T) {
	if _, err := cropUserAvatar([]byte("these are notes, not a picture")); err == nil {
		t.Fatal("a file that is not a picture must be refused")
	} else if got := err.Error(); got != "only PNG, JPEG, GIF and WebP pictures can be an avatar" {
		t.Errorf("refusal = %q, want the formats an avatar can be cut from", got)
	}
	if _, err := cropUserAvatar(nil); err == nil {
		t.Fatal("an empty file must be refused")
	}
	if _, err := cropUserAvatar(avatarTestOversizedPNG(t, 20000, 20000)); err == nil {
		t.Fatal("a picture of 400 megapixels must be refused before it is decoded")
	} else if !strings.Contains(err.Error(), "megapixels") {
		t.Errorf("refusal = %q, want the pixel limit it broke", err.Error())
	}

	// A file over the source limit is refused from its size alone, without
	// being read.
	huge := filepath.Join(t.TempDir(), "huge.png")
	file, err := os.Create(huge)
	if err != nil {
		t.Fatalf("Create(%s): %v", huge, err)
	}
	if err := file.Truncate(maxUserAvatarSourceBytes + 1); err != nil {
		_ = file.Close()
		t.Fatalf("Truncate(%s): %v", huge, err)
	}
	_ = file.Close()
	if _, err := readUserAvatarSource(huge); err == nil {
		t.Fatal("a picture file over the source limit must be refused")
	}
	if _, err := readUserAvatarSource(t.TempDir()); err == nil {
		t.Error("a folder must be refused")
	}
}

// userAvatarWindow opens a demo window whose settings are a real file on disk,
// so the avatar it keeps is the avatar its settings folder holds.
func userAvatarWindow(t *testing.T) (*Model, *ui.Tester, string) {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "studio.json")
	demo := NewDemo(fixedNow())
	opts := demo.Options(fixedNow, app.PlatformMacOS)
	opts.ConfigPath = configPath
	shell, err := app.NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell: %v", err)
	}
	if err := demo.Load(shell); err != nil {
		t.Fatalf("demo.Load: %v", err)
	}
	model, err := NewModel(shell, demo, fixedNow)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	t.Cleanup(model.Close)
	if err := model.ShowView(stage.ViewConversation); err != nil {
		t.Fatalf("ShowView(conversation): %v", err)
	}
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	return model, tt, configPath
}

// TestUserAvatarIsKeptInTheSettingsFolderAndPaintedBesideMessages proves the
// picture a person picks is cut into an avatar inside the Studio settings
// folder, that the crop outlives the file it came from, that the transcript
// paints it without a restart and that resetting goes back to the default
// letter plate.
func TestUserAvatarIsKeptInTheSettingsFolderAndPaintedBesideMessages(t *testing.T) {
	model, tt, configPath := userAvatarWindow(t)
	tt.Frame()
	appendUserMessage(t, model, tt, "first", "Hello there")
	if _, ok := tt.Find("Message letter avatar"); !ok {
		t.Fatalf("a message of a person with no avatar shows the default letter plate (texts %q)", tt.Texts())
	}

	picked := avatarTestFile(t, "portrait.png", avatarTestBands(300, 100))
	model.pickImages = func() ([]string, error) { return []string{picked}, nil }
	model.openSettingsPage(settingsTabAppearance)
	tt.Frame()
	press(t, tt, "Settings section Profile")
	if _, ok := tt.Find("Default avatar preview"); !ok {
		t.Fatalf("the settings page shows no preview of the default avatar (texts %q)", tt.Texts())
	}
	click(t, tt, "Choose avatar")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Shell().UserAvatar() == userAvatarRef },
		"the chosen picture becomes the avatar of this window")

	stored := filepath.Join(filepath.Dir(configPath), userAvatarFolder, userAvatarFile)
	raw, err := os.ReadFile(stored)
	if err != nil {
		t.Fatalf("the settings folder holds no avatar: %v", err)
	}
	avatar := avatarTestPixels(t, raw)
	if got := avatar.Bounds().Size(); got.X != userAvatarSide || got.Y != userAvatarSide {
		t.Fatalf("the stored avatar is %dx%d, want %dx%d", got.X, got.Y, userAvatarSide, userAvatarSide)
	}
	if !avatarTestIsColour(avatar, userAvatarSide/2, userAvatarSide/2, avatarTestGreen) {
		t.Errorf("the stored avatar is %v, want the middle of the picture it was cut from",
			avatar.At(userAvatarSide/2, userAvatarSide/2))
	}
	settings, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read the saved settings: %v", err)
	}
	if !bytes.Contains(settings, []byte(userAvatarRef)) {
		t.Fatalf("the settings file does not carry the avatar: %s", settings)
	}

	// The picture the avatar was cut from is only ever read once: deleting it
	// changes nothing about the avatar the window keeps.
	if err := os.Remove(picked); err != nil {
		t.Fatalf("Remove(%s): %v", picked, err)
	}
	model.refresh()
	tt.Frame()
	if model.userAvatarBitmap() == nil {
		t.Fatal("the avatar stopped working once the picture it was cut from was gone")
	}

	// The transcript painted the message it already drew again, without a
	// restart.
	tt.Frame()
	if _, ok := tt.Find("Message avatar"); !ok {
		t.Errorf("no message shows the chosen avatar (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Message letter avatar"); ok {
		t.Error("a message still shows the default letter plate after the avatar was chosen")
	}

	click(t, tt, "Reset to default")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.Shell().UserAvatar() == "" },
		"resetting goes back to the default avatar")
	if _, err := os.Stat(stored); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the stored avatar is still there after a reset: %v", err)
	}
	settings, err = os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read the saved settings after the reset: %v", err)
	}
	if bytes.Contains(settings, []byte("userAvatar")) {
		t.Fatalf("the settings file still carries an avatar after a reset: %s", settings)
	}
	tt.Frame()
	if _, ok := tt.Find("Message letter avatar"); !ok {
		t.Errorf("the transcript did not go back to the default letter plate (texts %q)", tt.Texts())
	}
	if box, ok := tt.Find("Message avatar"); ok {
		t.Errorf("a message still shows the avatar after a reset: %v (texts %q)", box, tt.Texts())
	}
}

// TestUserAvatarRefusesAFileThatIsNotAPicture proves the settings page says why
// a file can not be an avatar, and that nothing is stored when it can not.
func TestUserAvatarRefusesAFileThatIsNotAPicture(t *testing.T) {
	model, tt, configPath := userAvatarWindow(t)
	tt.Frame()
	appendUserMessage(t, model, tt, "first", "Hello there")

	notes := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notes, []byte("these are notes, not a picture"), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", notes, err)
	}
	model.pickImages = func() ([]string, error) { return []string{notes}, nil }
	model.openSettingsPage(settingsTabAppearance)
	tt.Frame()
	press(t, tt, "Settings section Profile")
	click(t, tt, "Choose avatar")
	tt.Frame()

	if got := model.Shell().UserAvatar(); got != "" {
		t.Fatalf("UserAvatar = %q, want none for a file that is not a picture", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(configPath), userAvatarFolder, userAvatarFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a file that is not a picture left an avatar behind: %v", err)
	}
	waitUntil(t, tt, 5*time.Second, func() bool { return model.avatarNotice.Get() != "" },
		"the settings page reports the picture it could not use")
	if !tt.HasText("Only PNG, JPEG, GIF and WebP pictures can be an avatar") {
		t.Errorf("the settings page says nothing about the refusal (texts %q)", tt.Texts())
	}
	if _, ok := tt.Find("Message letter avatar"); !ok {
		t.Error("the transcript must keep the default letter plate when no avatar was stored")
	}
}

// TestUserAvatarRefusalReadsInTheActiveLanguage proves the reason a picture can
// not be an avatar is said in the language the window runs in: the reason is
// carried as a catalog key, so a zh-TW window never mixes an English reason
// into a Chinese sentence.
func TestUserAvatarRefusalReadsInTheActiveLanguage(t *testing.T) {
	model, tt, configPath := userAvatarWindow(t)
	tt.Frame()
	appendUserMessage(t, model, tt, "first", "Hello there")

	notes := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notes, []byte("these are notes, not a picture"), 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", notes, err)
	}
	model.pickImages = func() ([]string, error) { return []string{notes}, nil }
	model.setLocale(i18n.LocaleZhTW)
	model.openSettingsPage(settingsTabAppearance)
	tt.Frame()
	press(t, tt, "Settings section Profile")
	click(t, tt, i18n.T(i18n.LocaleZhTW, "Choose avatar"))
	tt.Frame()

	waitUntil(t, tt, 5*time.Second, func() bool { return model.avatarNotice.Get() != "" },
		"the settings page reports the picture it could not use")
	if got, want := model.avatarNotice.Get(), i18n.T(i18n.LocaleZhTW, "only PNG, JPEG, GIF and WebP pictures can be an avatar"); got != want {
		t.Fatalf("zh-TW avatar refusal = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(configPath), userAvatarFolder, userAvatarFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a file that is not a picture left an avatar behind: %v", err)
	}
	if !tt.HasText(i18n.T(i18n.LocaleZhTW, "only PNG, JPEG, GIF and WebP pictures can be an avatar")) {
		t.Errorf("the settings page does not paint the zh-TW refusal (texts %q)", tt.Texts())
	}
	for _, key := range []string{
		"the picture is empty",
		"only PNG, JPEG, GIF and WebP pictures can be an avatar",
		"the picture can not be read as an image",
		"the picture can not be decoded",
		"the picture is %dx%d pixels, and an avatar is cut from at most %d megapixels",
		"%s can not be read",
		"%s is a folder, not a picture",
		"%s is %s, and a picture an avatar is cut from can be at most %s",
		"%s is larger than %s, the most a picture an avatar is cut from can be",
		"the avatar folder can not be created: %s",
		"the avatar can not be written: %s",
		"the avatar can not be replaced: %s",
	} {
		for _, locale := range []i18n.Locale{i18n.LocaleZhTW, i18n.LocaleZhCN, i18n.LocaleJA} {
			if got := i18n.T(locale, key); got == key || strings.TrimSpace(got) == "" {
				t.Errorf("T(%q, %q) = %q, want a translation of the avatar reason", locale, key, got)
			}
		}
	}
}

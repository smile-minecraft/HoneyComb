package studio

import (
	"bytes"
	"fmt"
	"image"
	"path"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/bmp"
)

// lightboxZoom controls how the unified image lightbox scales its image.
type lightboxZoom uint8

const (
	lightboxZoomFit lightboxZoom = iota
	lightboxZoomActual
)

// lightboxSource records which host surface opened the lightbox so each pane
// only mounts the overlay when it owns the active image until top-level wiring.
type lightboxSource uint8

const (
	lightboxSourceConversation lightboxSource = iota
	lightboxSourceDeck
)

// lightboxImage holds the active image shown by the unified image lightbox.
type lightboxImage struct {
	ID        string
	Name      string
	Width     int
	Height    int
	Bytes     int
	Bitmap    *ui.Bitmap
	SVG       *ui.SVG
	Problem   string
	Zoom      lightboxZoom
	Source    lightboxSource
	FocusBack bool
}

// formatImageDimensions formats positive pixel dimensions as "W x H".
func formatImageDimensions(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	return fmt.Sprintf("%d x %d", width, height)
}

// decodeWorkspaceBitmap decodes raster bytes (including PNG, JPEG, GIF, WebP
// and BMP) into a bitmap bounded by maxSide on its longest edge.
func decodeWorkspaceBitmap(data []byte, maxSide int) *ui.Bitmap {
	if len(data) == 0 {
		return nil
	}
	if bitmap := decodeImage(data, maxSide); bitmap != nil {
		return bitmap
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	if maxSide > 0 {
		if longest := longestSide(img.Bounds()); longest > maxSide {
			img = resizeTo(img, float64(maxSide)/float64(longest))
		}
	}
	return ui.NewBitmap(img)
}

// openImageLightbox opens img in the unified image lightbox.
func (m *Model) openImageLightbox(img lightboxImage) {
	if img.ID == "" {
		img.ID = img.Name
	}
	if img.ID == "" {
		img.ID = "lightbox-image"
	}
	if strings.TrimSpace(img.Name) == "" {
		img.Name = "Image"
	}
	m.images.setLightbox(img)
	m.openedImage.Set(img.ID)
	m.refresh()
}

// closeImageLightbox dismisses the active image lightbox.
func (m *Model) closeImageLightbox() {
	m.images.clearLightbox()
	m.openedImage.Set("")
	m.refresh()
}

// setImageLightboxZoom switches the active lightbox between Fit and Actual size.
func (m *Model) setImageLightboxZoom(zoom lightboxZoom) {
	m.images.setLightboxZoom(zoom)
	m.refresh()
}

// activeLightbox returns the currently open lightbox image, or nil when closed.
func (m *Model) activeLightbox() *lightboxImage {
	id := m.openedImage.Get()
	if id == "" {
		return nil
	}
	if lb := m.images.getLightbox(); lb != nil && lb.ID == id {
		return lb
	}
	// Fallback for callers that set openedImage directly to a transcript image ID.
	state := m.images.get(id)
	if state.stamp() != "ready" {
		return nil
	}
	w, h, _ := imageSize(state.Data)
	if (w <= 0 || h <= 0) && state.Big != nil {
		bw, bh := state.Big.Size()
		w, h = bw, bh
	}
	return &lightboxImage{
		ID:        id,
		Name:      imageKind(imageMIME(state.Data)),
		Width:     w,
		Height:    h,
		Bytes:     len(state.Data),
		Bitmap:    state.Big,
		Source:    lightboxSourceConversation,
		FocusBack: true,
	}
}

// openComposerImage opens a prepared composer attachment thumbnail in the lightbox.
func (m *Model) openComposerImage(img composerImage) {
	if img.Preparing || len(img.Data) == 0 {
		return
	}
	w, h, _ := imageSize(img.Data)
	big := decodeWorkspaceBitmap(img.Data, imagePreviewSide)
	if big == nil {
		big = img.Bitmap
	}
	if (w <= 0 || h <= 0) && big != nil {
		w, h = big.Size()
	}
	name := strings.TrimSpace(img.Name)
	if name == "" {
		name = "Attached image"
	}
	m.openImageLightbox(lightboxImage{
		ID:        fmt.Sprintf("composer-%d", img.ID),
		Name:      name,
		Width:     w,
		Height:    h,
		Bytes:     len(img.Data),
		Bitmap:    big,
		Source:    lightboxSourceConversation,
		FocusBack: true,
	})
}

// openWorkspaceImageLightbox opens a workspace image asset in the lightbox.
func (m *Model) openWorkspaceImageLightbox(rel string, asset *workspaceImageAsset) {
	if asset == nil {
		return
	}
	big := asset.big
	if !asset.meta.SVG && big == nil && len(asset.data) > 0 {
		big = decodeWorkspaceBitmap(asset.data, imagePreviewSide)
		asset.big = big
	}
	if big == nil {
		big = asset.preview
	}
	w, h := asset.meta.Width, asset.meta.Height
	if (w <= 0 || h <= 0) && big != nil {
		w, h = big.Size()
	}
	if (w <= 0 || h <= 0) && asset.svg != nil {
		sw, sh := asset.svg.Size()
		w, h = int(sw), int(sh)
	}
	m.openImageLightbox(lightboxImage{
		ID:      "workspace:" + rel,
		Name:    filepath.Base(rel),
		Width:   w,
		Height:  h,
		Bytes:   asset.meta.Bytes,
		Bitmap:  big,
		SVG:     asset.svg,
		Problem: asset.problem,
		Source:  lightboxSourceDeck,
	})
}

// openMarkdownImageLightbox opens an inline Markdown image in the lightbox.
func (m *Model) openMarkdownImageLightbox(label, address string, bitmap *ui.Bitmap, svg *ui.SVG, bytesLen int, source lightboxSource) {
	if bitmap == nil && svg == nil {
		return
	}
	name := strings.TrimSpace(label)
	if name == "" || name == "no description" {
		clean, _, _ := strings.Cut(address, "?")
		if base := path.Base(clean); base != "." && base != "/" && base != "" {
			name = base
		} else {
			name = "Image"
		}
	}
	var w, h int
	if bitmap != nil {
		w, h = bitmap.Size()
	} else if svg != nil {
		sw, sh := svg.Size()
		w, h = int(sw), int(sh)
	}
	m.openImageLightbox(lightboxImage{
		ID:        "markdown:" + address + ":" + name,
		Name:      name,
		Width:     w,
		Height:    h,
		Bytes:     bytesLen,
		Bitmap:    bitmap,
		SVG:       svg,
		Source:    source,
		FocusBack: source == lightboxSourceConversation,
	})
}

// imageLightboxView renders the unified full-surface image lightbox overlay.
// It can be mounted locally by panes now or at the top-level window view.
func (m *Model) imageLightboxView() {
	m.read()
	lb := m.activeLightbox()
	if lb == nil {
		return
	}
	focusBack := lb.FocusBack
	ui.Column().Label("Opened image").Role(ui.RoleDialog).Focusable().TabStop(false).FocusRing(false).
		AutoFocus().OnKey(func(k ui.KeyEvent) bool {
		if k.Key != ui.KeyEscape || k.Mods != 0 {
			return false
		}
		m.act(func() error {
			m.closeImageLightbox()
			return nil
		})
		if focusBack {
			m.composerFocus.Set(true)
		}
		return true
	}).Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
		s.Padding(16, 20), s.Gap(12),
		s.Background(func() s.Color { return m.pal.Get().Token("bgCanvas").Alpha(0.94) }),
	).Children(func() {
		ui.Row().Label("Image lightbox toolbar").Style(
			s.Width(s.Fill), s.Height(32), s.NoShrink(true),
			s.Align(s.Center), s.Gap(12),
		).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Text(lb.Name).Style(
					m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true), s.Shrink(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary"))),
				)
				if dims := formatImageDimensions(lb.Width, lb.Height); dims != "" {
					ui.Text(dims).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
				if lb.Bytes > 0 {
					ui.Text(humanSize(lb.Bytes)).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
			})
			ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(6)).Children(func() {
				m.textButton("Fit", func() bool {
					m.read()
					cur := m.activeLightbox()
					return cur != nil && cur.Zoom == lightboxZoomFit
				}, func() {
					m.setImageLightboxZoom(lightboxZoomFit)
				}).Label("Fit")
				m.textButton("Actual size", func() bool {
					m.read()
					cur := m.activeLightbox()
					return cur != nil && cur.Zoom == lightboxZoomActual
				}, func() {
					m.setImageLightboxZoom(lightboxZoomActual)
				}).Label("Actual size")
				asButton(ui.Row()).Label("Close the image").Tooltip("Close the image").Style(
					s.Height(26), s.Padding(0, 10), s.Radius(cornerControl), s.Align(s.Center),
					s.Cursor(s.CursorPointer), s.Background(m.tok("bgSurface")),
				).OnClick(m.closeImageLightbox).Children(func() {
					ui.Text("Close").Style(m.uiText(12, s.TextColor(m.tok("textPrimary"))))
				})
			})
		})
		ui.Box().Label("Close image backdrop").Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
			s.Align(s.Center), s.Justify(s.Center),
		).OnClick(m.closeImageLightbox).Children(func() {
			ui.Dynamic(func() {
				m.read()
				cur := m.activeLightbox()
				if cur == nil {
					return
				}
				m.imageLightboxContent(cur)
			})
		})
	})
}

// imageLightboxContent draws the active lightbox image in Fit or Actual size mode.
func (m *Model) imageLightboxContent(lb *lightboxImage) {
	if lb.Problem != "" {
		ui.Text(lb.Problem).Style(m.uiText(12, s.TextColor(m.tok("textSecondary"))))
		return
	}
	if lb.Bitmap == nil && lb.SVG == nil {
		ui.Text("This image can not be shown at full size.").Style(
			m.uiText(12, s.TextColor(m.tok("textSecondary"))),
		)
		return
	}
	if lb.Zoom == lightboxZoomActual {
		ui.ScrollView().Label("Actual size image").Style(
			s.Width(s.Fill), s.Height(s.Fill),
		).Children(func() {
			ui.Row().Style(s.Padding(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				if lb.SVG != nil {
					w, h := lb.SVG.Size()
					if w <= 0 || h <= 0 {
						w, h = float32(lb.Width), float32(lb.Height)
					}
					if w <= 0 || h <= 0 {
						w, h = 480, 480
					}
					ui.Image(lb.SVG).Label(lb.Name).Style(s.Width(s.Length(w)), s.Height(s.Length(h)), s.NoShrink(true))
					return
				}
				w, h := lb.Width, lb.Height
				if w <= 0 || h <= 0 {
					w, h = lb.Bitmap.Size()
				}
				ui.Image(lb.Bitmap).Label(lb.Name).Style(s.Width(s.Length(w)), s.Height(s.Length(h)), s.NoShrink(true))
			})
		})
		return
	}
	if lb.SVG != nil {
		ui.Image(lb.SVG).Label(lb.Name).Style(s.Width(s.Fill), s.Height(s.Fill))
		return
	}
	ui.Image(lb.Bitmap).Label(lb.Name).Style(s.Width(s.Fill), s.Height(s.Fill))
}

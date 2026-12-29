package mobileui

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

const workspaceMonoFont = "monospace"

func (m *Model) loadWorkspaceFiles() {
	if m.opts.ListFiles == nil || !m.link.Peek().Online {
		return
	}
	view := m.workspace
	project := view.project.Peek()
	if project == "" {
		return
	}
	if view.cancelTree != nil {
		view.cancelTree()
	}
	ctx, cancel := context.WithCancel(context.Background())
	view.cancelTree = cancel
	view.treeError.Set("")
	post := ui.Current().Post
	m.opts.Async(func() {
		_, err := m.opts.ListFiles(ctx, project)
		post(func() {
			if ctx.Err() == nil {
				if err != nil && m.ctl.Workspace().Files().TreeError == "" {
					view.treeError.Set(err.Error())
				}
				m.bump()
			}
			cancel()
		})
	})
}

func (m *Model) openWorkspaceFile(path string) {
	if m.opts.ReadFile == nil || !m.link.Peek().Online {
		return
	}
	view := m.workspace
	project := view.project.Peek()
	if view.cancelFile != nil {
		view.cancelFile()
	}
	ctx, cancel := context.WithCancel(context.Background())
	view.cancelFile = cancel
	view.fileError.Set("")
	post := ui.Current().Post
	m.opts.Async(func() {
		_, err := m.opts.ReadFile(ctx, project, path)
		post(func() {
			if ctx.Err() == nil {
				if err != nil && m.ctl.Workspace().Files().FileError == "" {
					view.fileError.Set(err.Error())
				}
				m.bump()
			}
			cancel()
		})
	})
}

func (m *Model) closeWorkspaceFile() {
	if m.workspace.cancelFile != nil {
		m.workspace.cancelFile()
	}
	m.ctl.Workspace().ClearFile()
	m.workspace.fileError.Set("")
	m.bump()
}

func (m *Model) workspaceFilesView(tablet bool) {
	files := func() app.WorkspaceFiles { m.rev.Get(); return m.ctl.Workspace().Files() }
	ui.Show(func() bool { return !m.link.Get().Online }, func() {
		m.emptyJellyState("files", "Files are offline", "Connect to your broker to browse project files.", "", nil)
	}, func() {
		ui.Show(func() bool { return m.workspace.project.Get() == "" }, func() {
			m.emptyJellyState("folder", "No projects", "Register a project in Studio to browse its files.", "", nil)
		}, func() {
			ui.Show(func() bool { return files().SelectedPath != "" }, func() {
				m.workspaceFileViewer(files)
			}, func() { m.workspaceTree(files, tablet) })
		})
	})
}

func (m *Model) workspaceTree(files func() app.WorkspaceFiles, tablet bool) {
	view := m.workspace
	ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12, 4, 16), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.TextInput(view.query).Capitalize(ui.CapitalizeNone).Autocorrect(false).
			Label("Search files").Placeholder("Search files").
			Style(s.Grow(1), s.MinWidth(0), s.Height(36), s.FontSize(13), s.Padding(0, 10))
		m.workspaceIconButton("Refresh files", workspaceRefreshGlyph, m.loadWorkspaceFiles).
			Disabled(func() bool { return m.opts.ListFiles == nil || files().TreeLoading })
	})

	type treeStatus struct {
		length             int
		loading, truncated bool
		errorText          string
	}
	ui.DynamicOn(func() treeStatus {
		f := files()
		problem := firstNonempty(f.TreeError, view.treeError.Get())
		if f.SelectedPath == "" {
			problem = firstNonempty(problem, view.fileError.Get())
		}
		return treeStatus{len(f.Entries), f.TreeLoading, f.Truncated, problem}
	}, func(status treeStatus) {
		switch {
		case status.errorText != "":
			m.workspaceMessage(status.errorText, app.TokenSignalRed)
		case status.loading:
			m.workspaceMessage("Loading files…", app.TokenTextMuted)
		case status.truncated:
			m.workspaceMessage("File list truncated", app.TokenTextMuted)
		case status.length == 0:
			m.workspaceMessage("No files to show", app.TokenTextMuted)
		}
	})

	rows := ui.NewMemoFunc(func() []client.ProjectFileEntry {
		view.fold.Get()
		return visibleWorkspaceFiles(files().Entries, view.expanded, view.query.Get())
	}, slices.Equal[[]client.ProjectFileEntry])
	ui.Show(func() bool { return len(rows.Get()) == 0 && strings.TrimSpace(view.query.Get()) != "" }, func() {
		m.workspaceMessage("No matching files", app.TokenTextMuted)
	})
	height := float32(44)
	if tablet {
		height = 34
	}
	selectedPath := ui.NewMemo(func() string { return files().SelectedPath })
	ui.List(rows, func(entry client.ProjectFileEntry) client.ProjectFileEntry { return entry }, func(entry client.ProjectFileEntry, row ui.ListRow) {
		m.workspaceTreeRow(entry, row, selectedPath.Get)
	}).RowHeight(height).Label("File tree").Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.BorderWidth(0), s.Background(s.Transparent),
	)
}

// The daemon lists a directory before its descendants. Search reveals matches
// and their ancestors without changing the user's folder expansion.
func visibleWorkspaceFiles(entries []client.ProjectFileEntry, expanded map[string]bool, query string) []client.ProjectFileEntry {
	query = strings.ToLower(strings.TrimSpace(query))
	var visible []client.ProjectFileEntry
	matches := make(map[string]bool)
	if query != "" {
		for _, entry := range entries {
			if strings.Contains(strings.ToLower(entry.Path), query) {
				for p := entry.Path; p != "." && p != "/" && !matches[p]; p = path.Dir(p) {
					matches[p] = true
				}
			}
		}
	}
	for _, entry := range entries {
		if query != "" {
			if matches[entry.Path] {
				visible = append(visible, entry)
			}
			continue
		}
		shown := true
		for parent := path.Dir(entry.Path); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if !expanded[parent] {
				shown = false
				break
			}
		}
		if shown {
			visible = append(visible, entry)
		}
	}
	return visible
}

func (m *Model) workspaceTreeRow(entry client.ProjectFileEntry, row ui.ListRow, selectedPath func() string) {
	view := m.workspace
	open := func() bool {
		view.fold.Get()
		return view.expanded[entry.Path] || strings.TrimSpace(view.query.Get()) != ""
	}
	el := row.Element().Label(entry.Path)
	if entry.Dir {
		el.Expanded(open)
	}
	el.OnClick(func() {
		if entry.Dir {
			view.expanded[entry.Path] = !view.expanded[entry.Path]
			view.fold.Set(view.fold.Peek() + 1)
		} else {
			m.openWorkspaceFile(entry.Path)
		}
	})
	selected := func() bool { return entry.Path == selectedPath() }
	el.Checked(selected)
	ui.Row().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Padding(0, 12, 0, 10+float32(min(6, strings.Count(entry.Path, "/")))*10),
		s.Background(func() s.Color {
			if selected() {
				return m.selectionFill()
			}
			return s.Transparent
		}),
	).Children(func() {
		ui.Box().Style(s.Width(14), s.NoShrink(true)).Children(func() {
			if entry.Dir {
				m.iconInk(func(p *ui.Painter, r ui.Rect, ink s.Color) {
					if open() {
						polyline(p, r, ink, false, [2]float32{5, 8}, [2]float32{12, 15}, [2]float32{19, 8})
					} else {
						polyline(p, r, ink, false, [2]float32{8, 5}, [2]float32{15, 12}, [2]float32{8, 19})
					}
				}, 12, func() s.Color {
					open()
					return m.pal.Get().Color(app.TokenTextMuted)
				})
			}
		})
		icon := "files"
		if entry.Dir {
			icon = "folder"
		}
		m.jellyIconView(icon, 16)
		ui.Text(path.Base(entry.Path)).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(13))
		if !entry.Dir {
			ui.Text(workspaceSize(entry.Size)).Style(s.FontSize(11), s.NoShrink(true), s.TextColor(m.tok(app.TokenTextMuted)))
		}
	})
}

func (m *Model) workspaceFileViewer(files func() app.WorkspaceFiles) {
	type preview struct {
		path, errorText string
		loading         bool
		content         client.ProjectFileContent
	}
	ui.Column().Label("File viewer").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(7, 14, 0, 14), s.NoShrink(true)).Children(func() {
			m.workspaceButton("Back to files", m.closeWorkspaceFile)
		})
		ui.DynamicOn(func() preview {
			f := files()
			return preview{f.SelectedPath, firstNonempty(f.FileError, m.workspace.fileError.Get()), f.FileLoading, f.FileContent}
		}, func(view preview) {
			if view.path == "" {
				m.emptyJellyState("files", "Select a file", "Choose a file from the tree to open a read-only preview.", "", nil)
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Padding(10, 16, 12, 16), s.NoShrink(true), s.Gap(6)).Children(func() {
				ui.Text(view.path).Style(s.Width(s.Fill), s.FontSize(15), s.FontWeight(s.Semibold))
				if view.content.Path != "" {
					meta := workspaceSize(view.content.Size)
					if view.content.Truncated {
						meta += "  ·  Truncated"
					}
					ui.Text(meta).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
				}
			})
			switch {
			case view.loading:
				m.workspaceMessage("Loading file…", app.TokenTextMuted)
			case view.errorText != "":
				m.workspaceMessage(view.errorText, app.TokenSignalRed)
				ui.Row().Style(s.Padding(4, 16)).Children(func() {
					m.workspaceButton("Retry file", func() { m.openWorkspaceFile(view.path) })
				})
			case view.content.Binary:
				m.emptyJellyState("files", "Binary file", "A text preview is unavailable.", "", nil)
			default:
				m.workspaceCode(view.path, view.content.Content)
			}
		})
	})
}

func (m *Model) workspaceCode(filePath, content string) {
	// Feed the virtual list fixed-height lines so a large preview stays
	// scrollable. Wide source lines can scroll sideways without wrapping.
	type codeLine struct {
		number int
		spans  []codeSpan
	}
	content = strings.TrimSuffix(content, "\n")
	var rawLines []string
	var widest int
	for text := range strings.SplitSeq(content, "\n") {
		text = strings.ReplaceAll(strings.TrimSuffix(text, "\r"), "\t", "    ")
		cols := 0
		for _, ch := range text {
			cols++
			if ch >= 0x1100 {
				cols++ // leave room for wide glyphs in the fallback font
			}
		}
		widest = max(widest, cols)
		rawLines = append(rawLines, text)
	}
	highlighted := highlightCodeLines(filePath, rawLines)
	lines := make([]codeLine, len(rawLines))
	for i := range rawLines {
		lines[i] = codeLine{number: i + 1, spans: highlighted[i]}
	}
	ui.List(lines, func(line codeLine) int { return line.number }, func(line codeLine, _ ui.ListRow) {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Font(workspaceMonoFont), s.FontSize(13)).Children(func() {
			ui.Text(strconv.Itoa(line.number)).Style(
				s.Width(50), s.Height(s.Fill), s.Padding(0, 10), s.NoShrink(true), s.TextAlign(s.End),
				s.TextColor(m.tok(app.TokenTextMuted)), s.Background(m.tok(app.TokenBgElevated)),
			)
			ui.Spans(func() []ui.Span { return m.styleCodeSpans(line.spans) }).Style(
				s.Padding(0, 12), s.NoShrink(true), s.NoWrap(true),
			)
		})
	}).RowHeight(21).RowWidth(74+float32(widest)*8.6).Label("Read-only code").Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.BorderWidth(0),
		s.Background(m.tok(app.TokenBgSurface)),
	)
}

func (m *Model) workspaceMessage(message string, token app.Token) {
	ui.Text(message).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(6, 14), s.FontSize(12), s.TextColor(m.tok(token)))
}

func workspaceSize(bytes int64) string {
	const kib = 1 << 10
	switch {
	case bytes >= kib*kib:
		return fmt.Sprintf("%.1f MiB", float64(bytes)/(kib*kib))
	case bytes >= kib:
		return fmt.Sprintf("%.1f KiB", float64(bytes)/kib)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func firstNonempty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func workspaceRefreshGlyph(p *ui.Painter, r ui.Rect, ink s.Color) {
	curve := new(ui.Path)
	x, y := grid(r, 20, 11)
	curve.MoveTo(x, y)
	cx, cy := grid(r, 19, 4)
	x, y = grid(r, 12, 4)
	curve.QuadTo(cx, cy, x, y)
	cx, cy = grid(r, 4, 4)
	x, y = grid(r, 4, 12)
	curve.QuadTo(cx, cy, x, y)
	cx, cy = grid(r, 4, 20)
	x, y = grid(r, 12, 20)
	curve.QuadTo(cx, cy, x, y)
	cx, cy = grid(r, 17, 20)
	x, y = grid(r, 20, 16)
	curve.QuadTo(cx, cy, x, y)
	p.StrokePath(curve, iconStroke, ink)
	polyline(p, r, ink, false, [2]float32{14, 11}, [2]float32{20, 11}, [2]float32{20, 5})
}

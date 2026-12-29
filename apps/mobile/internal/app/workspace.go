package app

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

const terminalOutputLimit = 64 << 10

type TerminalStatus uint8

const (
	TerminalIdle TerminalStatus = iota
	TerminalConnecting
	TerminalRunning
	TerminalExited
	TerminalError
)

type TerminalState struct {
	Status    TerminalStatus
	PTYID     string
	ProjectID string
	Title     string
	ExitCode  int
	Error     string
}

type WorkspaceFiles struct {
	Entries      []client.ProjectFileEntry
	Truncated    bool
	TreeLoading  bool
	TreeError    string
	SelectedPath string
	FileContent  client.ProjectFileContent
	FileLoading  bool
	FileError    string
}

// WorkspaceState owns the reads for one selected project and one terminal. A
// request keeps its sequence number only until a newer read or selection wins.
type WorkspaceState struct {
	mu          sync.RWMutex
	agent       *AgentState
	selected    string
	fileProject string
	files       WorkspaceFiles
	treeRequest uint64
	fileRequest uint64
	terminal    TerminalState
	output      terminalBuffer
}

func (w *WorkspaceState) selectedProject(projects []ProjectOption) string {
	for _, project := range projects {
		if project.ID == w.selected {
			return w.selected
		}
	}
	if session, ok := w.agent.SelectedSession(); ok && session.ProjectID != "" {
		if len(projects) == 0 {
			return session.ProjectID
		}
		for _, project := range projects {
			if project.ID == session.ProjectID {
				return session.ProjectID
			}
		}
	}
	if len(projects) == 0 {
		return w.selected
	}
	return projects[0].ID
}

func (w *WorkspaceState) SelectedProjectID() string {
	projects := w.agent.Projects()
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.selectedProject(projects)
}

func (w *WorkspaceState) SetSelectedProjectID(id string) {
	projects := w.agent.Projects()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.selected = id
	w.useFileProject(w.selectedProject(projects))
}

func (w *WorkspaceState) useFileProject(projectID string) {
	if projectID != w.fileProject {
		w.fileProject = projectID
		w.files = WorkspaceFiles{}
		w.treeRequest++
		w.fileRequest++
	}
}

func (w *WorkspaceState) Files() WorkspaceFiles {
	projects := w.agent.Projects()
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.fileProject != w.selectedProject(projects) {
		return WorkspaceFiles{}
	}
	files := w.files
	files.Entries = slices.Clone(files.Entries)
	return files
}

// SetTreeLoading starts a listing of the selected project and returns the
// sequence number needed to publish its result. Zero never owns the view.
func (w *WorkspaceState) SetTreeLoading(ctx context.Context, projectID string) uint64 {
	projects := w.agent.Projects()
	w.mu.Lock()
	defer w.mu.Unlock()
	if ctx.Err() != nil || projectID == "" || projectID != w.selectedProject(projects) {
		return 0
	}
	w.useFileProject(projectID)
	w.treeRequest++
	w.files.TreeLoading, w.files.TreeError = true, ""
	return w.treeRequest
}

func (w *WorkspaceState) SetProjectFiles(request uint64, result client.ProjectFilesResult, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if request == 0 || request != w.treeRequest {
		return
	}
	w.files.TreeLoading = false
	if err != nil {
		w.files.TreeError = err.Error()
		return
	}
	w.files.Entries = slices.Clone(result.Entries)
	w.files.Truncated = result.Truncated
}

func (w *WorkspaceState) SetFileLoading(ctx context.Context, projectID, path string) uint64 {
	projects := w.agent.Projects()
	w.mu.Lock()
	defer w.mu.Unlock()
	if ctx.Err() != nil || projectID == "" || projectID != w.selectedProject(projects) {
		return 0
	}
	w.useFileProject(projectID)
	w.fileRequest++
	w.files.SelectedPath = path
	w.files.FileContent = client.ProjectFileContent{}
	w.files.FileLoading, w.files.FileError = true, ""
	return w.fileRequest
}

func (w *WorkspaceState) SetFileContent(request uint64, content client.ProjectFileContent, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if request == 0 || request != w.fileRequest {
		return
	}
	w.files.FileLoading = false
	if err != nil {
		w.files.FileError = err.Error()
		return
	}
	w.files.FileContent = content
}

func (w *WorkspaceState) ClearFile() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fileRequest++
	w.files.SelectedPath = ""
	w.files.FileContent = client.ProjectFileContent{}
	w.files.FileLoading, w.files.FileError = false, ""
}

// Reset drops the old broker's workspace when the paired session ends.
func (w *WorkspaceState) Reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.selected, w.fileProject = "", ""
	w.files = WorkspaceFiles{}
	w.treeRequest++
	w.fileRequest++
	w.terminal = TerminalState{}
	w.output.clear()
}

func (w *WorkspaceState) Terminal() TerminalState {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.terminal
}

func (w *WorkspaceState) SetTerminal(state TerminalState) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if state.Status == TerminalConnecting {
		w.output.clear()
	}
	w.terminal = state
}

func (w *WorkspaceState) TerminalOutput() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.output.text()
}

func (w *WorkspaceState) AppendTerminalOutput(id string, data []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if id != "" && id == w.terminal.PTYID {
		w.output.write(data)
	}
}

func (w *WorkspaceState) ClearTerminalOutput() {
	w.mu.Lock()
	defer w.mu.Unlock()
	// Keep consuming a control sequence that was split across frames.
	w.output.head, w.output.size, w.output.line = 0, 0, 0
}

type terminalEscape uint8

const (
	terminalText terminalEscape = iota
	terminalEsc
	terminalEscIntermediate
	terminalCSI
	terminalString
	terminalStringEsc
)

type terminalBuffer struct {
	data       [terminalOutputLimit]byte
	head, size int
	line       int
	escape     terminalEscape
	cr         bool
}

func (b *terminalBuffer) clear() {
	b.head, b.size, b.line, b.escape, b.cr = 0, 0, 0, terminalText, false
}

func (b *terminalBuffer) text() string {
	end := min(b.head+b.size, len(b.data))
	text := string(b.data[b.head:end])
	if end-b.head < b.size {
		text += string(b.data[:b.size-(end-b.head)])
	}
	return strings.ToValidUTF8(text, "\uFFFD")
}

func (b *terminalBuffer) write(data []byte) {
	for _, ch := range data {
		switch b.escape {
		case terminalText:
			switch {
			case ch == 0x1b:
				b.escape = terminalEsc
			case ch == '\r':
				b.cr = true
			case ch == '\n':
				b.append(ch)
				b.line, b.cr = 0, false
			case ch == '\t' || ch >= ' ' && ch != 0x7f:
				if b.cr {
					// A bare CR starts a replacement line. CRLF above
					// instead preserves the last line the shell printed.
					b.size -= b.line
					b.line, b.cr = 0, false
				}
				b.append(ch)
				b.line++
			}
		case terminalEsc:
			switch {
			case ch == '[':
				b.escape = terminalCSI
			case ch == ']', ch == 'P', ch == 'X', ch == '^', ch == '_':
				b.escape = terminalString
			case ch >= 0x20 && ch <= 0x2f:
				b.escape = terminalEscIntermediate
			default:
				b.escape = terminalText
			}
		case terminalEscIntermediate:
			if ch >= 0x30 && ch <= 0x7e {
				b.escape = terminalText
			}
		case terminalCSI:
			if ch >= 0x40 && ch <= 0x7e {
				b.escape = terminalText
			}
		case terminalString:
			switch ch {
			case 0x07:
				b.escape = terminalText
			case 0x1b:
				b.escape = terminalStringEsc
			}
		case terminalStringEsc:
			if ch == '\\' || ch == 0x07 {
				b.escape = terminalText
			} else if ch != 0x1b {
				b.escape = terminalString
			}
		}
	}
}

func (b *terminalBuffer) append(ch byte) {
	b.data[(b.head+b.size)%len(b.data)] = ch
	if b.size == len(b.data) {
		b.head = (b.head + 1) % len(b.data)
		b.line = min(b.line, b.size-1)
		return
	}
	b.size++
}

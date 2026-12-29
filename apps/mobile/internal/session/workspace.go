package session

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

const (
	// Limit the preview independently of the Gateway's absolute read ceiling.
	workspacePreviewBytes = 128 << 10
	terminalCloseTimeout  = 3 * time.Second
	terminalNotFound      = -32004
)

var errNoTerminal = errors.New("session: no terminal is running")

// ListProjectFiles refreshes the selected project's read-only tree.
func (s *Session) ListProjectFiles(ctx context.Context, projectID string) (client.ProjectFilesResult, error) {
	rctx, cancel := s.workspaceContext(ctx)
	defer cancel()
	w := s.ctl.Workspace()
	s.filesMu.Lock()
	if err := rctx.Err(); err != nil {
		s.filesMu.Unlock()
		return client.ProjectFilesResult{}, err
	}
	request := w.SetTreeLoading(rctx, projectID)
	s.filesMu.Unlock()
	s.notifyApplied()
	result, err := s.rc.ProjectFiles(rctx, client.ProjectFilesParams{ProjectID: projectID})
	err = s.fail(err)
	w.SetProjectFiles(request, result, err)
	s.notifyApplied()
	return result, err
}

// ReadProjectFile opens a relative path as a bounded, read-only preview.
func (s *Session) ReadProjectFile(ctx context.Context, projectID, path string) (client.ProjectFileContent, error) {
	rctx, cancel := s.workspaceContext(ctx)
	defer cancel()
	w := s.ctl.Workspace()
	s.filesMu.Lock()
	if err := rctx.Err(); err != nil {
		s.filesMu.Unlock()
		return client.ProjectFileContent{}, err
	}
	request := w.SetFileLoading(rctx, projectID, path)
	s.filesMu.Unlock()
	s.notifyApplied()
	content, err := s.rc.ProjectFileRead(rctx, client.ProjectFileReadParams{
		ProjectID: projectID, Path: path, MaxBytes: workspacePreviewBytes,
	})
	err = s.fail(err)
	w.SetFileContent(request, content, err)
	s.notifyApplied()
	return content, err
}

func (s *Session) workspaceContext(ctx context.Context) (context.Context, context.CancelFunc) {
	rctx, timeout := rpcContext(ctx)
	rctx, cancel := context.WithCancel(rctx)
	stop := context.AfterFunc(s.workspaceCtx, cancel)
	if s.workspaceCtx.Err() != nil {
		cancel()
	}
	return rctx, func() {
		stop()
		cancel()
		timeout()
	}
}

// StartTerminal replaces the previous terminal with a project-scoped shell.
// Only the registered project and viewport size go into the start request.
func (s *Session) StartTerminal(ctx context.Context, projectID string, cols, rows uint16) error {
	rctx, cancel := s.workspaceContext(ctx)
	defer cancel()
	return s.fail(s.startTerminal(rctx, projectID, cols, rows))
}

func (s *Session) startTerminal(ctx context.Context, projectID string, cols, rows uint16) error {
	if projectID == "" || cols == 0 || rows == 0 {
		return errors.New("session: a project and a positive terminal size are required")
	}
	s.terminalMu.Lock()
	defer s.notifyApplied()
	defer s.terminalMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.closeTerminalLocked(); err != nil {
		return err
	}

	w := s.ctl.Workspace()
	state := app.TerminalState{Status: app.TerminalConnecting, ProjectID: projectID}
	w.SetTerminal(state)
	go s.notifyApplied()
	// Once the start is on the wire, give the Gateway time to return its
	// terminal ID even when the caller cancels. Shutdown can then close it.
	startCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rpcTimeout)
	defer cancel()
	stream, _, err := s.rc.OpenPTY(startCtx, client.PTYStart{ProjectID: projectID, Cols: cols, Rows: rows})
	if err != nil {
		state.Status, state.Error = app.TerminalError, err.Error()
		w.SetTerminal(state)
		return err
	}
	s.terminal, s.terminalID = stream, stream.ID()
	if err := ctx.Err(); err != nil {
		closeErr := s.closeTerminalLocked()
		if closeErr == nil {
			w.SetTerminal(app.TerminalState{ProjectID: projectID})
		}
		return errors.Join(err, closeErr)
	}
	state.Status, state.PTYID = app.TerminalRunning, stream.ID()
	w.SetTerminal(state)
	go s.readTerminal(stream)
	return nil
}

func (s *Session) readTerminal(stream *client.PTYStream) {
	w := s.ctl.Workspace()
	exit := make(chan *client.PTYEvent, 1)
	go func() {
		var exited *client.PTYEvent
		for event := range stream.Events() {
			switch event.Kind {
			case client.PTYEventTitle:
				s.terminalMu.Lock()
				if s.terminal == stream {
					state := w.Terminal()
					state.Title = event.Title
					w.SetTerminal(state)
				}
				s.terminalMu.Unlock()
				s.notifyApplied()
			case client.PTYEventExit:
				exited = &event
			}
		}
		exit <- exited
	}()

	buf := make([]byte, 16<<10)
	for {
		n, err := stream.Read(buf)
		if n > 0 {
			s.terminalMu.Lock()
			current := s.terminal == stream
			if current {
				w.AppendTerminalOutput(stream.ID(), buf[:n])
			}
			s.terminalMu.Unlock()
			if current {
				s.notifyApplied()
			}
		}
		if err != nil {
			break
		}
	}
	exited := <-exit
	s.terminalMu.Lock()
	if s.terminal != stream {
		s.terminalMu.Unlock()
		return
	}
	state := w.Terminal()
	err := s.closeTerminalLocked()
	if err == nil {
		state.PTYID = ""
	}
	switch {
	case err != nil:
		state.Status, state.Error = app.TerminalError, err.Error()
	case exited != nil:
		state.Status, state.ExitCode = app.TerminalExited, exited.ExitCode
	default:
		state.Status, state.Error = app.TerminalError, "Terminal connection lost"
	}
	w.SetTerminal(state)
	s.terminalMu.Unlock()
	_ = s.fail(err)
	s.notifyApplied()
}

func (s *Session) runningTerminal(ctx context.Context) (*client.PTYStream, error) {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.terminal == nil || s.ctl.Workspace().Terminal().Status != app.TerminalRunning {
		return nil, errNoTerminal
	}
	return s.terminal, nil
}

func (s *Session) WriteTerminal(ctx context.Context, data []byte) error {
	rctx, cancel := s.workspaceContext(ctx)
	defer cancel()
	stream, err := s.runningTerminal(rctx)
	if err != nil {
		return err
	}
	return stream.Write(data)
}

func (s *Session) ResizeTerminal(ctx context.Context, cols, rows uint16) error {
	rctx, cancel := s.workspaceContext(ctx)
	defer cancel()
	stream, err := s.runningTerminal(rctx)
	if err != nil {
		return err
	}
	return stream.Resize(cols, rows)
}

func (s *Session) CloseTerminal(ctx context.Context) error {
	rctx, cancel := s.workspaceContext(ctx)
	defer cancel()
	s.terminalMu.Lock()
	if err := rctx.Err(); err != nil {
		s.terminalMu.Unlock()
		return err
	}
	err := s.closeTerminalLocked()
	if err == nil {
		w := s.ctl.Workspace()
		w.SetTerminal(app.TerminalState{ProjectID: w.Terminal().ProjectID})
	}
	s.terminalMu.Unlock()
	s.notifyApplied()
	return s.fail(err)
}

// closeTerminalLocked also closes the broker's shell. The input context can
// already be cancelled by shutdown, so cleanup gets its own short deadline.
func (s *Session) closeTerminalLocked() error {
	w := s.ctl.Workspace()
	state := w.Terminal()
	if s.terminalID == "" {
		return nil
	}
	stream := s.terminal
	s.terminal = nil
	ctx, cancel := context.WithTimeout(context.Background(), terminalCloseTimeout)
	defer cancel()
	err := s.rc.ClosePTY(ctx, s.terminalID)
	if stream != nil {
		_ = stream.Close()
	}
	var rpcErr *client.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == terminalNotFound {
		err = nil // A daemon restart or a previous close already removed it.
	}
	if err != nil {
		state.Status, state.PTYID, state.Error = app.TerminalError, s.terminalID, err.Error()
		w.SetTerminal(state)
		return fmt.Errorf("session: close the broker terminal: %w", err)
	}
	s.terminalID = ""
	return nil
}

// Close shuts down the paired session, including any shell it started, before
// releasing the transport used to close that shell.
func (s *Session) Close() error {
	closed := false
	s.closeOnce.Do(func() {
		closed = true
		s.cancelWorkspace()
		s.terminalMu.Lock()
		s.closeErr = errors.Join(s.closeTerminalLocked(), s.rc.Close())
		s.terminal = nil
		s.terminalMu.Unlock()
		s.filesMu.Lock()
		s.ctl.Workspace().Reset()
		s.filesMu.Unlock()
	})
	if closed {
		s.notifyApplied()
	}
	return s.closeErr
}

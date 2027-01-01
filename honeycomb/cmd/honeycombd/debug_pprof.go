package main

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/debugprof"
)

// startDebugProfile starts the on-demand pprof socket of this boot. An empty
// path leaves the profiler off: nothing listens, no socket file is created and
// the mutex profile of the runtime stays off, so a daemon started without the
// flag carries no profiling surface at all. When the flag is given, the socket
// is a unix domain socket created 0600 inside a directory only its owner
// reaches; the profiling socket is never TCP.
func (d *Daemon) startDebugProfile() error {
	path := strings.TrimSpace(d.cfg.DebugProfileSocket)
	if path == "" {
		return nil
	}
	server, err := debugprof.New(debugprof.Options{Path: path})
	if err != nil {
		return fmt.Errorf("honeycombd: debug profile socket: %w", err)
	}
	if err := server.Start(); err != nil {
		return fmt.Errorf("honeycombd: debug profile socket: %w", err)
	}
	d.mu.Lock()
	d.debugProfile = server
	d.mu.Unlock()
	d.logger.Info("debug profile socket serving", "socket", server.SocketPath())
	return nil
}

// stopDebugProfile closes the profiling socket and removes the file it
// created. A daemon that never started one does nothing here.
func (d *Daemon) stopDebugProfile() error {
	d.mu.Lock()
	server := d.debugProfile
	d.debugProfile = nil
	d.mu.Unlock()
	if server == nil {
		return nil
	}
	return server.Close()
}

// DebugProfileSocketPath reports the profiling socket of this boot, or the
// empty string while the profiler is off. The hc CLI and the tests read it to
// find the socket without guessing the path.
func (d *Daemon) DebugProfileSocketPath() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.debugProfile == nil {
		return ""
	}
	return d.debugProfile.SocketPath()
}

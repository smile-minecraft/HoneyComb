package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// remoteStopTimeout bounds how long letting go of one remote listener may take
// before the daemon stops waiting for it.
const remoteStopTimeout = 5 * time.Second

// webDirName is the directory inside the data directory a companion web bundle
// is dropped into, which is where the daemon finds one without a flag.
const webDirName = "web"

// webBundleIndex is the file that makes a directory a web bundle: without it
// there is no page for a phone to open, so the directory is not served.
const webBundleIndex = "index.html"

// webBundlePresent reports whether dir holds the index.html of a web bundle.
func webBundlePresent(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, webBundleIndex))
	return err == nil && !info.IsDir()
}

// validateRemoteGatewayAddr holds the listener of paired devices to a loopback
// TCP address. The gateway refuses a wildcard or any other address reachable
// from the network; this also refuses a unix socket, because that listener is
// the one a phone reaches over the network stack.
func validateRemoteGatewayAddr(addr string) error {
	if strings.HasPrefix(addr, "unix://") || strings.HasPrefix(addr, "pipe://") {
		return fmt.Errorf("the remote listener serves a loopback TCP address, not %q", addr)
	}
	return gateway.ValidateListenAddr(gateway.ListenConfig{Addr: addr, AuthEnabled: true})
}

// shutdownServer stops one HTTP server and its listener under ctx. A server or
// listener that is gone already reports nothing: letting go of a listener on
// purpose is not a failure of the daemon, so Errors() stays quiet about it.
func shutdownServer(ctx context.Context, srv *http.Server, ln net.Listener) error {
	var firstErr error
	if srv != nil {
		if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = srv.Close()
			firstErr = err
		}
	}
	if ln != nil {
		if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// stopRemoteServer stops one remote listener on a bounded context of its own,
// which is what a switch of the listener runs on.
func stopRemoteServer(srv *http.Server, ln net.Listener) error {
	ctx, cancel := context.WithTimeout(context.Background(), remoteStopTimeout)
	defer cancel()
	return shutdownServer(ctx, srv, ln)
}

// takeRemoteListener removes the remote listener from the daemon and hands it
// to the caller, who stops it. The daemon serves no remote listener from then
// on, and a stop that fails leaves nothing half served behind.
func (d *Daemon) takeRemoteListener() (*http.Server, net.Listener) {
	d.remoteMu.Lock()
	defer d.remoteMu.Unlock()
	srv, ln := d.remoteHTTP, d.remoteLn
	d.remoteHTTP, d.remoteLn = nil, nil
	return srv, ln
}

// stopRemoteListener stops the remote listener of this boot, if it has one.
func (d *Daemon) stopRemoteListener(ctx context.Context) error {
	srv, ln := d.takeRemoteListener()
	if srv == nil && ln == nil {
		return nil
	}
	return shutdownServer(ctx, srv, ln)
}

// bindRemoteListener serves the authenticated listener of paired devices on one
// loopback address, replacing the listener this boot had. A listener that
// already serves the very address the caller asked for lets go of the port
// first, because no port is bound twice; any other address is bound before the
// old listener is stopped, so an address that can not be bound leaves the one
// that works alone.
func (d *Daemon) bindRemoteListener(addr string) error {
	d.remoteMu.Lock()
	current := d.remoteLn
	d.remoteMu.Unlock()
	if current != nil && current.Addr().String() == addr {
		if err := stopRemoteServer(d.takeRemoteListener()); err != nil {
			return err
		}
	}
	ln, err := gateway.ListenLocal(gateway.ListenConfig{Addr: addr, AuthEnabled: true})
	if err != nil {
		return fmt.Errorf("honeycombd: listen on %s: %w", addr, err)
	}
	srv := d.httpServer(d.remote.Handler())
	d.remoteMu.Lock()
	oldSrv, oldLn := d.remoteHTTP, d.remoteLn
	d.remoteHTTP, d.remoteLn = srv, ln
	d.remoteMu.Unlock()
	go d.serve("remote", srv, ln)
	if oldSrv == nil && oldLn == nil {
		return nil
	}
	// The listener that was replaced is stopped on purpose: serve reports only a
	// listener that died on its own, so Errors() stays quiet about this one.
	return stopRemoteServer(oldSrv, oldLn)
}

// applyRemoteGateway makes the daemon serve one remote listener setting: it
// binds the address when the listener is switched on and lets go of it when it
// is switched off. The address must be validated by validateRemoteGatewayAddr
// before it gets here.
func (d *Daemon) applyRemoteGateway(enabled bool, address string) error {
	d.remoteSwitch.Lock()
	defer d.remoteSwitch.Unlock()
	if d.closing.Load() {
		return errors.New("the daemon is closing")
	}
	if d.remoteManagedByFlag {
		return fmt.Errorf("this daemon serves the remote listener on the address given by -addr (%s), which it can not switch while it runs",
			strings.TrimSpace(d.cfg.Address))
	}
	if !enabled {
		return stopRemoteServer(d.takeRemoteListener())
	}
	addr := strings.TrimSpace(address)
	if addr == "" {
		addr = DefaultRemoteGatewayAddress
	}
	return d.bindRemoteListener(addr)
}

// remoteGatewayStatus reports the stored setting, the listener bound right now
// and whether the -addr flag of this boot owns it.
func (d *Daemon) remoteGatewayStatus() client.RemoteGatewayStatus {
	d.remoteMu.Lock()
	defer d.remoteMu.Unlock()
	status := client.RemoteGatewayStatus{
		Address:       DefaultRemoteGatewayAddress,
		Listening:     d.remoteLn != nil,
		ManagedByFlag: d.remoteManagedByFlag,
	}
	if d.remoteManagedByFlag {
		// The flag owns the listener of this boot: the stored switch is not what
		// serves the device, and a caller reading the status is told so.
		status.Enabled = d.remoteLn != nil
		status.Address = strings.TrimSpace(d.cfg.Address)
	} else {
		stored := d.settings.RemoteGateway()
		status.Enabled, status.Address = stored.Enabled, stored.Address
	}
	if d.remoteLn != nil {
		status.ListenAddr = d.remoteLn.Addr().String()
	}
	return status
}

// handleRemoteGatewayGet answers remoteGateway.get. It is served on the trusted
// local socket alone: a paired device arrived through this listener and never
// reads or moves it.
func (d *Daemon) handleRemoteGatewayGet(_ context.Context, _ json.RawMessage) (any, error) {
	return d.remoteGatewayStatus(), nil
}

// handleRemoteGatewaySet answers remoteGateway.set: it moves or stops the
// listener of paired devices without restarting the daemon and stores the
// setting for the next boot. A daemon whose listener address came from the
// -addr flag refuses the call, because that address is not its own to change.
func (d *Daemon) handleRemoteGatewaySet(_ context.Context, params json.RawMessage) (any, error) {
	var p client.RemoteGatewayUpdate
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	addr := strings.TrimSpace(p.Address)
	if addr == "" {
		addr = DefaultRemoteGatewayAddress
	}
	if err := validateRemoteGatewayAddr(addr); err != nil {
		return nil, invalidParams("%v", err)
	}
	if err := d.applyRemoteGateway(p.Enabled, addr); err != nil {
		return nil, invalidParams("%v", err)
	}
	if err := d.settings.SetRemoteGateway(p.Enabled, addr); err != nil {
		// The listener is switched already, so put it back to what the file
		// still holds: a running daemon never serves what was not stored.
		stored := d.settings.RemoteGateway()
		_ = d.applyRemoteGateway(stored.Enabled, stored.Address)
		return nil, internalError(err)
	}
	return d.remoteGatewayStatus(), nil
}

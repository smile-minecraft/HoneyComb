package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// InProcessStarter opens a full-duplex stream to a provider that runs inside the
// host process. The host drives it exactly like a provider subprocess, but no
// executable is started, so a session costs no OS process.
type InProcessStarter func(ctx context.Context, caps ProviderCapabilities, profile AgentProfile) (io.ReadWriteCloser, error)

// WithInProcessStarter registers the stream starter of one provider. Start uses
// it instead of launching caps.Command when the provider id matches; a provider
// without a registered starter keeps starting as a subprocess.
func WithInProcessStarter(providerID string, starter InProcessStarter) Option {
	return func(cfg *clientConfig) {
		id := strings.TrimSpace(providerID)
		if id == "" || starter == nil {
			return
		}
		if cfg.inProcess == nil {
			cfg.inProcess = map[string]InProcessStarter{}
		}
		cfg.inProcess[id] = starter
	}
}

// inProcessStarter returns the starter registered for the provider of the
// client, if any.
func (c *Client) inProcessStarter() (InProcessStarter, bool) {
	starter, ok := c.cfg.inProcess[strings.TrimSpace(c.caps.ID)]
	if !ok || starter == nil {
		return nil, false
	}
	return starter, true
}

// startInProcess binds the client to the stream the starter opened instead of a
// provider process. The stream is closed with the client, and when ctx ends, so
// a cancelled host context ends the provider the way a killed subprocess does.
func (c *Client) startInProcess(ctx context.Context, starter InProcessStarter) (*Client, error) {
	stream, err := starter(ctx, c.caps.clone(), c.profile.clone())
	if err != nil {
		c.releaseIsolation()
		return nil, fmt.Errorf("%w: starting in-process provider %q: %w", ErrTransport, c.caps.ID, err)
	}
	if stream == nil {
		c.releaseIsolation()
		return nil, fmt.Errorf("%w: in-process provider %q opened no stream", ErrTransport, c.caps.ID)
	}
	c.transport = &streamTransport{stream: stream}
	c.encoder = json.NewEncoder(c.transport)
	c.closeOnContext(ctx)
	c.start()
	return c, nil
}

// closeOnContext closes the stream when ctx ends, which ends the read loop and
// with it the client. The watcher stops as soon as the client ended by itself,
// so no goroutine outlives the connection.
func (c *Client) closeOnContext(ctx context.Context) {
	if ctx == nil || ctx.Done() == nil {
		return
	}
	transport := c.transport
	go func() {
		select {
		case <-ctx.Done():
			_ = transport.Close()
		case <-c.done:
		}
	}()
}

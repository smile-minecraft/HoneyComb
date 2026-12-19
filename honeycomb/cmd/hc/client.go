package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// File names inside a honeycombd data directory, matched to the daemon.
const (
	socketFileName   = "honeycombd.sock"
	databaseFileName = "honeycomb.db"
	daemonBinaryName = "honeycombd"
)

// dialDaemon builds the client of one daemon socket.
func dialDaemon(socketPath string, timeout time.Duration) (client.HoneyCombClient, error) {
	return client.NewLocalClient(client.LocalConfig{SocketPath: socketPath, Timeout: timeout})
}

// daemonAnswers reports whether a daemon answers a request on the socket. It is
// how start refuses to collide with a daemon that is already serving.
func daemonAnswers(socketPath string) bool {
	conn, err := net.DialTimeout("unix", socketPath, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// dataDir reports the data directory hc assumes when no flag is given.
func (c *cli) dataDir() string {
	if fromEnv := strings.TrimSpace(c.lookupEnv(dataDirEnv)); fromEnv != "" {
		return fromEnv
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".honeycomb"
	}
	return filepath.Join(home, ".honeycomb")
}

// resolveSocket reports the daemon socket to talk to: the flag, then the
// environment, then the socket inside the data directory.
func (c *cli) resolveSocket(flagValue string) string {
	if fromFlag := strings.TrimSpace(flagValue); fromFlag != "" {
		return fromFlag
	}
	if fromEnv := strings.TrimSpace(c.lookupEnv(socketEnv)); fromEnv != "" {
		return fromEnv
	}
	return filepath.Join(c.dataDir(), socketFileName)
}

// connect dials the daemon on socketPath.
func (c *cli) connect(socketPath string) (client.HoneyCombClient, error) {
	dial := c.dial
	if dial == nil {
		dial = dialDaemon
	}
	return dial(socketPath, c.timeout)
}

// callResult decodes one RPC result into out.
func callResult(ctx context.Context, daemon client.HoneyCombClient, method string, params any, out any) error {
	raw, err := daemon.Call(ctx, method, params)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

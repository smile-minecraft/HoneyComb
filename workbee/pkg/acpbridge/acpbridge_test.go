package acpbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// newTestBroker builds a broker on a temporary data root.
func newTestBroker(t *testing.T) *swarm.LocalBroker {
	t.Helper()
	broker, err := swarm.NewBroker(swarm.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("swarm.NewBroker: %v", err)
	}
	t.Cleanup(func() { _ = broker.Close(context.Background()) })
	return broker
}

func TestNewRequiresABroker(t *testing.T) {
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	t.Cleanup(func() {
		_ = inReader.Close()
		_ = inWriter.Close()
		_ = outReader.Close()
		_ = outWriter.Close()
	})

	_, err := New(Config{In: inReader, Out: outWriter})
	if !errors.Is(err, swarm.ErrInvalidSpec) {
		t.Fatalf("New(Config without broker) = %v, want ErrInvalidSpec", err)
	}
}

func TestServerAnswersInitializeOverInMemoryPipes(t *testing.T) {
	broker := newTestBroker(t)
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	t.Cleanup(func() {
		_ = inReader.Close()
		_ = inWriter.Close()
		_ = outReader.Close()
		_ = outWriter.Close()
	})

	server, err := New(Config{
		Broker:  broker,
		DataDir: t.TempDir(),
		In:      inReader,
		Out:     outWriter,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx) }()

	request := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":1}}\n"
	if _, err := inWriter.Write([]byte(request)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	scanner := bufio.NewScanner(outReader)
	scanner.Buffer(make([]byte, 0, 64*1024), DefaultMaxMessageBytes)
	if !scanner.Scan() {
		t.Fatalf("no response line was read: %v", scanner.Err())
	}

	var response struct {
		ID     json.RawMessage `json:"id"`
		Result struct {
			ProtocolVersion int `json:"protocolVersion"`
			AgentInfo       struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"agentInfo"`
			AgentCapabilities struct {
				LoadSession bool `json:"loadSession"`
			} `json:"agentCapabilities"`
		} `json:"result"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &response); err != nil {
		t.Fatalf("decode response %q: %v", scanner.Text(), err)
	}
	if string(response.ID) != "1" {
		t.Fatalf("response id = %s, want 1", response.ID)
	}
	if response.Result.ProtocolVersion != DefaultProtocolVersion {
		t.Fatalf("protocolVersion = %d, want %d", response.Result.ProtocolVersion, DefaultProtocolVersion)
	}
	if response.Result.AgentInfo.Name != swarm.Name {
		t.Fatalf("agentInfo.name = %q, want %q", response.Result.AgentInfo.Name, swarm.Name)
	}
	if strings.TrimSpace(response.Result.AgentInfo.Version) == "" {
		t.Fatal("agentInfo.version is empty")
	}
	if !response.Result.AgentCapabilities.LoadSession {
		t.Fatal("agentCapabilities.loadSession is false, want session/load support")
	}

	cancel()
	_ = inWriter.Close()
	if err := <-served; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("Serve() = %v, want a clean stop", err)
	}
	if err := server.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
}

package main

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"
)

func TestLocalIPCFlagDefaultsOffAndOptsIn(t *testing.T) {
	var errOut bytes.Buffer

	runOpts, err := parseRunOptions([]string{"--prompt", "check"}, &errOut)
	if err != nil {
		t.Fatalf("parseRunOptions: %v", err)
	}
	if runOpts.localIPC {
		t.Fatal("run --local-ipc is on by default, want off")
	}
	runOpts, err = parseRunOptions([]string{"--prompt", "check", "--local-ipc"}, &errOut)
	if err != nil {
		t.Fatalf("parseRunOptions --local-ipc: %v", err)
	}
	if !runOpts.localIPC {
		t.Fatal("run --local-ipc was not parsed")
	}

	for _, command := range []string{"acp", "mcp"} {
		serveOpts, err := parseServeOptions(command, nil, &errOut)
		if err != nil {
			t.Fatalf("parseServeOptions(%s): %v", command, err)
		}
		if serveOpts.localIPC {
			t.Fatalf("%s --local-ipc is on by default, want off", command)
		}
		serveOpts, err = parseServeOptions(command, []string{"--local-ipc"}, &errOut)
		if err != nil {
			t.Fatalf("parseServeOptions(%s --local-ipc): %v", command, err)
		}
		if !serveOpts.localIPC {
			t.Fatalf("%s --local-ipc was not parsed", command)
		}
	}
}

func TestLocalIPCFlagUsageDocumentsSeatbeltLimit(t *testing.T) {
	for _, want := range []string{
		"macOS",
		"off by default",
		"localhost",
		"all local interface addresses",
		"0.0.0.0",
		"Linux rejects it",
		"Windows keeps refusing execution",
	} {
		if !strings.Contains(localIPCFlagUsage, want) {
			t.Errorf("localIPCFlagUsage misses %q: %s", want, localIPCFlagUsage)
		}
	}

	var errOut bytes.Buffer
	_, err := parseRunOptions([]string{"-h"}, &errOut)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseRunOptions -h error = %v, want flag.ErrHelp", err)
	}
	help := errOut.String()
	for _, want := range []string{"-local-ipc", "localhost", "0.0.0.0"} {
		if !strings.Contains(help, want) {
			t.Errorf("run help misses %q:\n%s", want, help)
		}
	}
}

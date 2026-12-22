package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// bufferStreams builds streams whose input is in and whose output is captured.
func bufferStreams(in string) (streams, *bytes.Buffer, *bytes.Buffer) {
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	return streams{in: strings.NewReader(in), out: out, err: errOut}, out, errOut
}

func TestDispatchWithoutArgumentsPrintsTheUsage(t *testing.T) {
	io0, out, errOut := bufferStreams("")

	if code := dispatch(nil, io0); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want nothing", out.String())
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Fatalf("stderr = %q, want the usage", errOut.String())
	}
}

func TestDispatchHelpListsEveryCommand(t *testing.T) {
	io0, out, errOut := bufferStreams("")

	if code := dispatch([]string{"help"}, io0); code != exitOK {
		t.Fatalf("exit code = %d, want %d", code, exitOK)
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr = %q, want nothing", errOut.String())
	}
	for _, name := range []string{"run", "acp", "mcp", "doctor", "version"} {
		if !strings.Contains(out.String(), name) {
			t.Fatalf("usage = %q, want it to mention %q", out.String(), name)
		}
	}
}

func TestDispatchRejectsAnUnknownCommand(t *testing.T) {
	io0, _, errOut := bufferStreams("")

	if code := dispatch([]string{"bee"}, io0); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), "unknown command") {
		t.Fatalf("stderr = %q, want an unknown command error", errOut.String())
	}
}

func TestVersionCommandReportsTheBuild(t *testing.T) {
	io0, out, _ := bufferStreams("")

	if code := dispatch([]string{"version"}, io0); code != exitOK {
		t.Fatalf("exit code = %d, want %d", code, exitOK)
	}
	if !strings.Contains(out.String(), swarm.Version) {
		t.Fatalf("stdout = %q, want the version %q", out.String(), swarm.Version)
	}
	if !strings.Contains(out.String(), protocol.Version) {
		t.Fatalf("stdout = %q, want the protocol version %q", out.String(), protocol.Version)
	}
}

func TestVersionCommandReportsInjectedVersion(t *testing.T) {
	previous := version
	version = "9.8.7-test"
	defer func() { version = previous }()

	io0, out, _ := bufferStreams("")

	if code := dispatch([]string{"version"}, io0); code != exitOK {
		t.Fatalf("exit code = %d, want %d", code, exitOK)
	}
	if !strings.Contains(out.String(), "workbee 9.8.7-test ") {
		t.Fatalf("stdout = %q, want the injected version", out.String())
	}
}

func TestStringListCollectsRepeatedAndCommaSeparatedValues(t *testing.T) {
	var list stringList
	for _, value := range []string{"workbee/pkg/**", "workbee/cmd/**, workbee/internal/**", "  ", ""} {
		if err := list.Set(value); err != nil {
			t.Fatalf("Set(%q): %v", value, err)
		}
	}
	want := []string{"workbee/pkg/**", "workbee/cmd/**", "workbee/internal/**"}
	got := list.copy()
	if len(got) != len(want) {
		t.Fatalf("values = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("values = %v, want %v", got, want)
		}
	}
	if list.String() != strings.Join(want, ",") {
		t.Fatalf("String() = %q, want the comma separated values", list.String())
	}
}

func TestResolveDataDirPrefersTheFlagThenTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(dataDirEnv, "/from/env")

	if got := resolveDataDir(dir); got != dir {
		t.Fatalf("resolveDataDir(%q) = %q, want the flag value", dir, got)
	}
	if got := resolveDataDir(""); got != "/from/env" {
		t.Fatalf("resolveDataDir() = %q, want the environment value", got)
	}
}

func TestResolveModelPrefersTheFlagThenTheEnvironment(t *testing.T) {
	t.Setenv(modelEnv, "env-model")

	if got := resolveModel("flag-model"); got != "flag-model" {
		t.Fatalf("resolveModel = %q, want the flag value", got)
	}
	if got := resolveModel(""); got != "env-model" {
		t.Fatalf("resolveModel = %q, want the environment value", got)
	}
	t.Setenv(modelEnv, "")
	if got := resolveModel(""); got != defaultModel {
		t.Fatalf("resolveModel = %q, want the default %q", got, defaultModel)
	}
}

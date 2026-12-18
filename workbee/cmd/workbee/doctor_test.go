package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

func TestDoctorJSONReportDescribesTheEnvironment(t *testing.T) {
	io0, out, errOut := bufferStreams("")
	dataDir := t.TempDir()

	code := dispatch([]string{"doctor", "--json", "--data-dir", dataDir}, io0)

	var report doctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode report %q: %v", out.String(), err)
	}
	if report.Name != swarm.Name || report.Version != swarm.Version {
		t.Fatalf("report identity = %q %q, want %q %q", report.Name, report.Version, swarm.Name, swarm.Version)
	}
	if report.ProtocolVersion != protocol.Version {
		t.Fatalf("protocol version = %q, want %q", report.ProtocolVersion, protocol.Version)
	}
	if report.GOOS != runtime.GOOS || report.GOARCH != runtime.GOARCH {
		t.Fatalf("platform = %q/%q, want %q/%q", report.GOOS, report.GOARCH, runtime.GOOS, runtime.GOARCH)
	}
	if report.GoVersion == "" {
		t.Fatal("the report carries no Go version")
	}
	if report.Sandbox.Detail == "" {
		t.Fatal("the sandbox check carries no detail")
	}
	if report.Git.Detail == "" {
		t.Fatal("the git check carries no detail")
	}
	if report.Config.DataDir != dataDir {
		t.Fatalf("data dir = %q, want %q", report.Config.DataDir, dataDir)
	}
	if !report.Config.DataDirWritable {
		t.Fatalf("data dir %q was reported as not writable", dataDir)
	}
	if report.Config.MaxConcurrentBees != swarm.MaxConcurrentBees {
		t.Fatalf("bee cap = %d, want %d", report.Config.MaxConcurrentBees, swarm.MaxConcurrentBees)
	}
	if report.Config.MaxHeavyExec != swarm.MaxHeavyExec {
		t.Fatalf("exec permits = %d, want %d", report.Config.MaxHeavyExec, swarm.MaxHeavyExec)
	}
	if report.Config.RAMLowWatermarkBytes != swarm.DefaultRAMLowWatermarkBytes {
		t.Fatalf("ram watermark = %d, want %d", report.Config.RAMLowWatermarkBytes, swarm.DefaultRAMLowWatermarkBytes)
	}
	if len(report.Config.Credentials) != 3 {
		t.Fatalf("credentials = %v, want three providers", report.Config.Credentials)
	}
	if report.Healthy != (report.Sandbox.OK && report.Git.OK) {
		t.Fatalf("healthy = %v, want the sandbox and git outcome", report.Healthy)
	}
	if (code == exitOK) != report.Healthy {
		t.Fatalf("exit code = %d with healthy %v", code, report.Healthy)
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr = %q, want nothing", errOut.String())
	}
}

func TestDoctorNeverPrintsCredentialValues(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "secret-anthropic-value")
	t.Setenv("OPENAI_API_KEY", "secret-openai-value")
	io0, out, _ := bufferStreams("")

	_ = dispatch([]string{"doctor", "--json"}, io0)

	if strings.Contains(out.String(), "secret-anthropic-value") || strings.Contains(out.String(), "secret-openai-value") {
		t.Fatalf("report = %q, want no credential value", out.String())
	}
	var report doctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	configured := map[string]bool{}
	for _, credential := range report.Config.Credentials {
		configured[credential.Provider] = credential.Set
	}
	if !configured["anthropic"] || !configured["openai"] {
		t.Fatalf("credentials = %v, want anthropic and openai configured", report.Config.Credentials)
	}
}

func TestDoctorTextReportCoversEverySection(t *testing.T) {
	io0, out, _ := bufferStreams("")

	_ = dispatch([]string{"doctor", "--data-dir", t.TempDir()}, io0)

	text := out.String()
	for _, section := range []string{"sandbox", "git", "configuration", "data dir", "default model", "bee cap", "exec permits", "healthy"} {
		if !strings.Contains(text, section) {
			t.Fatalf("report = %q, want the %q section", text, section)
		}
	}
	if strings.Contains(text, "{") {
		t.Fatalf("report = %q, want the human readable form", text)
	}
}

func TestDoctorRejectsAnUnknownFlag(t *testing.T) {
	io0, _, errOut := bufferStreams("")

	if code := dispatch([]string{"doctor", "--verbose"}, io0); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), "verbose") {
		t.Fatalf("stderr = %q, want the unknown flag", errOut.String())
	}

	io0, _, errOut = bufferStreams("")
	if code := dispatch([]string{"doctor", "extra"}, io0); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), "unexpected argument") {
		t.Fatalf("stderr = %q, want an unexpected argument error", errOut.String())
	}
}

func TestDataDirWritableHandlesMissingAndFilePaths(t *testing.T) {
	temp := t.TempDir()
	if !dataDirWritable(filepath.Join(temp, "missing", "nested")) {
		t.Fatal("a writable tree was reported as unwritable")
	}
	file := filepath.Join(temp, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if dataDirWritable(file) {
		t.Fatal("a file path was reported as a writable directory")
	}
	if dataDirWritable("") {
		t.Fatal("an empty data dir was reported as writable")
	}
	entries, err := os.ReadDir(temp)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".workbee-doctor-") {
			t.Fatalf("the writability probe left %q behind", entry.Name())
		}
	}
}

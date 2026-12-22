package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestStatusReportsTheInjectedVersion(t *testing.T) {
	previous := version
	version = "1.2.3-test"
	defer func() { version = previous }()

	var out bytes.Buffer
	if err := run([]string{"-status"}, &out); err != nil {
		t.Fatalf("run(-status) = %v", err)
	}
	if !strings.Contains(out.String(), "honeycomb-mobile 1.2.3-test (protocol=") {
		t.Fatalf("status = %q, want the injected version", out.String())
	}
}

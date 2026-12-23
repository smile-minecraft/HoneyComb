package main

import (
	"bytes"
	"testing"
)

func TestCarefulFlagDefaultsOffAndOptsIn(t *testing.T) {
	var errOut bytes.Buffer
	for _, on := range []bool{false, true} {
		var extra []string
		if on {
			extra = []string{"--careful"}
		}
		run, err := parseRunOptions(append([]string{"--prompt", "check"}, extra...), &errOut)
		if err != nil || run.careful != on {
			t.Errorf("run %v: careful = %v, err = %v", extra, run.careful, err)
		}
		for _, command := range []string{"acp", "mcp"} {
			serve, err := parseServeOptions(command, extra, &errOut)
			if err != nil || serve.careful != on {
				t.Errorf("%s %v: careful = %v, err = %v", command, extra, serve.careful, err)
			}
		}
	}
}

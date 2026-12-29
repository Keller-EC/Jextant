package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestVersionCommand(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRootCommand("v1.2.3")
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.HasPrefix(out.String(), "jextant v1.2.3 ") {
		t.Errorf("unexpected output: %q", out.String())
	}
}

func TestInvalidArgumentsFail(t *testing.T) {
	for _, args := range [][]string{{"no-such-command"}, {"version", "extra"}} {
		cmd := NewRootCommand("dev")
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
}

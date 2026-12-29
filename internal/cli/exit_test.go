package cli

import (
	"errors"
	"testing"
)

func TestExitCode(t *testing.T) {
	if got := ExitCode(nil); got != 0 {
		t.Errorf("nil error: got %d, want 0", got)
	}
	if got := ExitCode(errors.New("failed")); got != 1 {
		t.Errorf("generic error: got %d, want 1", got)
	}
	if got := ExitCode(&exitError{code: 2, err: errors.New("partial")}); got != 2 {
		t.Errorf("coded error: got %d, want 2", got)
	}
}

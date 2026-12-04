package main

import (
	"bytes"
	"strings"
	"testing"
)

// The arms of run that its split moves into helpers, pinned before the
// split (PLAN-2026-10-27-funclen Phase 6, D13).

// With no --home and no $HOME, a verb fails before it runs.
func TestRunWithoutAnyHome(t *testing.T) {
	t.Setenv("HOME", "")
	var out bytes.Buffer
	err := run([]string{"list", "--repo", plainCopy(t)}, &out)
	if err == nil || !strings.Contains(err.Error(), "$HOME") || out.Len() != 0 {
		t.Errorf("err = %v, output %q", err, out.String())
	}
}

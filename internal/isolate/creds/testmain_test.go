package creds

import (
	"os"
	"strings"
	"testing"
)

// TestMain scrubs GIT_* variables for fixture isolation.
func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_") {
			os.Unsetenv(k)
		}
	}
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	code := m.Run()
	cleanupSharedFyrBin()
	os.Exit(code)
}

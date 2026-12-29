package dream

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func installed(t *testing.T, home, goos string) map[string]string {
	t.Helper()
	return installedFor(t, dreamTimer, home, goos)
}

func installedFor(t *testing.T, tm Timer, home, goos string) map[string]string {
	t.Helper()
	files := map[string]string{}
	switch goos {
	case "linux":
		svc, tmr := tm.renderSystemd("/p/fyr", home, "/p")
		files[tm.servicePath(home)] = svc
		files[tm.timerPath(home)] = tmr
	case "darwin":
		_, plist := tm.Names(home)
		files[tm.plistPath(home)] = tm.renderLaunchd(plist, "/p/fyr", home, "/p")
	}
	for p, text := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func TestStatusLineLegacyDreamTimer(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if got := StatusLine(home); got != "never run; merged into fyr auto" {
		t.Fatalf("without unit: %q", got)
	}
	installed(t, home, runtime.GOOS)
	q := shellQuote(home)
	wantScratch := "never run; legacy dream timer installed: run fyr auto on --home " + q + " or fyr auto off --home " + q
	if got := StatusLine(home); got != wantScratch {
		t.Errorf("scratch unit:\ngot  %q\nwant %q", got, wantScratch)
	}

	real := t.TempDir()
	tm := dreamTimer
	tm.HomeDir = func() (string, error) { return real, nil }

	if got := tm.statusLine(real); got != "never run; merged into fyr auto" {
		t.Fatalf("real without unit: %q", got)
	}
	installedFor(t, tm, real, runtime.GOOS)
	wantReal := "never run; legacy dream timer installed: run fyr auto on or fyr auto off"
	if got := tm.statusLine(real); got != wantReal {
		t.Errorf("real unit:\ngot  %q\nwant %q", got, wantReal)
	}
}

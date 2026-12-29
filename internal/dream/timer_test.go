package dream

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"testing"
	"time"
)

func fakeManagerLookPath(t *testing.T, name string, code int) (func(string) (string, error), string) {
	t.Helper()
	calls := filepath.Join(t.TempDir(), "calls")
	script := "#!/bin/sh\necho \"$*\" >> \"" + calls + "\"\nexit " + string(rune('0'+code)) + "\n"
	bin := writeManagerScript(t, name, script)
	return lookPathOnly(name, bin), calls
}

func writeManagerScript(t *testing.T, name, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func lookPathOnly(name, path string) func(string) (string, error) {
	return func(file string) (string, error) {
		if file == name {
			return path, nil
		}
		return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
	}
}

func noManagerLookPath(file string) (string, error) {
	return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
}

func makeTimerHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	write(t, filepath.Join(home, ".local", "bin", "fyr"), "#!/bin/sh\n", fresh)
	return home
}

func timerForHome(home string, lookPath func(string) (string, error)) Timer {
	tm := dreamTimer
	if home != "" {
		tm.HomeDir = func() (string, error) { return home, nil }
	}
	tm.LookPath = lookPath
	return tm
}

func callsOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRemoveTimerSaysWhatItRemoved: the caller prints "removed" only when a
// unit of this home was on disk and is gone (the v2.1.0 gate: a removal that
// found nothing reported success).
func TestRemoveTimerSaysWhatItRemoved(t *testing.T) {
	t.Parallel()
	lookPath, _ := fakeManagerLookPath(t, "systemctl", 0)
	home := makeTimerHome(t)
	tm := timerForHome(home, lookPath)
	if err := tm.Install(home, "/usr/bin:/bin", "linux"); err != nil {
		t.Fatal(err)
	}
	if removed, err := tm.Remove(home, "linux"); err != nil || !removed {
		t.Errorf("an installed timer: removed=%v err=%v, want true", removed, err)
	}
	if removed, err := tm.Remove(home, "linux"); err != nil || removed {
		t.Errorf("nothing installed: removed=%v err=%v, want false", removed, err)
	}
}

func TestDreamTimerParallelSeam(t *testing.T) {
	t.Parallel()
	t.Run("concurrent-isolated-timer-fields", testDreamTimerParallelIsolatedFields)
	t.Run("isolated-manager-limit-timeout", testDreamTimerParallelLimitTimeout)
	t.Run("lookup-account-and-bug149-fallback", testDreamTimerParallelLookupAndFallback)
}

func testDreamTimerParallelIsolatedFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		goos    string
		manager string
	}{
		{name: "linux-a", goos: "linux", manager: "systemctl"},
		{name: "linux-b", goos: "linux", manager: "systemctl"},
		{name: "darwin-c", goos: "darwin", manager: "launchctl"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := makeTimerHome(t)
			other := t.TempDir()
			lookPath, calls := fakeManagerLookPath(t, tc.manager, 0)
			tm := timerForHome(home, lookPath)
			tm.ManagerLimit = 5 * time.Second

			if unit, plist := tm.Names(home); unit != unitName || plist != plistName {
				t.Fatalf("own HomeDir names = (%q, %q), want bare", unit, plist)
			}
			if unit, plist := tm.Names(other); unit == unitName || plist == plistName {
				t.Fatalf("other home got bare names = (%q, %q)", unit, plist)
			}
			if err := tm.Install(home, "/usr/bin:/bin", tc.goos); err != nil {
				t.Fatalf("Install: %v", err)
			}
			if !tm.InstalledHere(home, tc.goos) {
				t.Fatal("InstalledHere = false after Install")
			}
			if callsOf(t, calls) == "" {
				t.Fatalf("expected %s call recorded", tc.manager)
			}
			if removed, err := tm.Remove(home, tc.goos); err != nil || !removed {
				t.Fatalf("Remove = (%v, %v), want (true, nil)", removed, err)
			}
		})
	}
}

func testDreamTimerParallelLimitTimeout(t *testing.T) {
	t.Parallel()
	bin := writeManagerScript(t, "systemctl", "#!/bin/sh\nexec sleep 60\n")
	home := t.TempDir()
	tm := Timer{
		Unit:         "fyr-seam-limit",
		Plist:        "com.fyr.seam.limit",
		RemoveVerb:   "verb",
		StrictStop:   true,
		HomeDir:      func() (string, error) { return home, nil },
		LookPath:     lookPathOnly("systemctl", bin),
		ManagerLimit: 50 * time.Millisecond,
	}
	dir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fyr-seam-limit.timer"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := tm.Remove(home, "linux"); err == nil {
		t.Fatal("expected timed-out Remove error")
	}
}

func testDreamTimerParallelLookupAndFallback(t *testing.T) {
	t.Parallel()
	customHome := t.TempDir()
	other := t.TempDir()

	tmAcct := dreamTimer
	tmAcct.LookupAccount = func() (*user.User, error) { return &user.User{Uid: "1000", HomeDir: customHome}, nil }
	if u, p := tmAcct.Names(customHome); u != unitName || p != plistName {
		t.Fatalf("LookupAccount match = (%q, %q), want bare", u, p)
	}
	if u, p := tmAcct.Names(other); u == unitName || p == plistName {
		t.Fatalf("LookupAccount non-match = (%q, %q), want suffixed", u, p)
	}

	// Must-fail: unlisted account or empty HomeDir never grants bare names (BUG-149).
	tmUnlisted := dreamTimer
	tmUnlisted.LookupAccount = func() (*user.User, error) { return nil, user.UnknownUserIdError(os.Getuid()) }
	if u, p := tmUnlisted.Names(customHome); u == unitName || p == plistName {
		t.Fatalf("unlisted account got bare names = (%q, %q)", u, p)
	}
	tmEmpty := dreamTimer
	tmEmpty.LookupAccount = func() (*user.User, error) { return &user.User{Uid: "1000"}, nil }
	if u, p := tmEmpty.Names(customHome); u == unitName || p == plistName {
		t.Fatalf("empty account HomeDir got bare names = (%q, %q)", u, p)
	}

	// Clean fallback: zero-value seam fields use real account DB (never temp dir),
	// default manager limit, and exec.LookPath.
	zero := dreamTimer
	if u, p := zero.Names(customHome); u == unitName || p == plistName {
		t.Fatalf("zero-value Timer treated temp dir as real home: (%q, %q)", u, p)
	}
	if got := zero.managerLimit(); got != defaultManagerLimit {
		t.Fatalf("zero-value managerLimit = %v, want %v", got, defaultManagerLimit)
	}
	if _, err := zero.lookPath("fyr-nonexistent-manager-binary-xyz"); err == nil {
		t.Fatal("zero-value lookPath succeeded for nonexistent binary")
	}
}

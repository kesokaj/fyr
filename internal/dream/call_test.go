package dream

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

// A grandchild of the CLI that kept the output pipes (a language or MCP
// server it started) held cmd.Run past the deadline with dream.lock held, so
// every later run said "already running" and exited 0 (project
// review 2026-10-09, row 2, BUG-169). The CLI runs in its own process group,
// which the deadline kills whole; a grandchild that left the group is cut
// loose after the grace period.
func TestCallReturnsAtTheDeadlineDespiteAGrandchild(t *testing.T) {
	t.Parallel()

	for name, script := range map[string]string{
		"in the group":   "#!/bin/sh\nsleep 60 &\nsleep 60\n",
		"left the group": "#!/bin/sh\nsetsid sleep 60 &\necho $! > \"$PIDFILE\"\nsleep 60\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if strings.Contains(script, "setsid") {
				if _, err := exec.LookPath("setsid"); err != nil {
					t.Skip("no setsid on PATH")
				}
			}
			dir := t.TempDir()
			cli := filepath.Join(dir, "holder")
			// Keep script non-executable (0o644) and invoke via /bin/sh so parallel
			// go test -race runs never hit Linux ETXTBSY on freshly written scripts.
			if err := os.WriteFile(cli, []byte(script), 0o644); err != nil {
				t.Fatal(err)
			}
			pidfile := filepath.Join(dir, "pid")
			t.Cleanup(func() {
				if b, err := os.ReadFile(pidfile); err == nil {
					if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
						syscall.Kill(pid, syscall.SIGKILL)
					}
				}
			})
			done := make(chan error, 1)
			go func() {
				_, _, err := callWithin([]string{"/bin/sh", cli}, "", dir, append(os.Environ(), "PIDFILE="+pidfile), time.Second, 2*time.Second)
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "timed out") {
					t.Fatalf("want a timeout error, got %v", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("call did not return: a grandchild holding the pipes keeps Run blocked past the deadline")
			}
		})
	}
}

// A helper that outlives a CLI which exited 0 kept the pipes open: Run
// returned exec.ErrWaitDelay after the grace, so a finished run was reported
// as failed and its answer thrown away, and the helper was never killed
// (review of the BUG-169 fix, round 1). The answer is kept, and the group is
// killed once the CLI is done.
func TestCallKeepsTheAnswerWhenAHelperOutlivesTheCLI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cli := filepath.Join(dir, "holder")
	pidfile := filepath.Join(dir, "pid")
	// Non-executable (0o644) invoked via /bin/sh avoids Linux ETXTBSY races.
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nsleep 60 &\necho $! > \"$PIDFILE\"\necho answer\nexit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killPidFile(pidfile) })
	t0 := time.Now()
	out, _, err := callWithin([]string{"/bin/sh", cli}, "", dir, append(os.Environ(), "PIDFILE="+pidfile), 30*time.Second, 2*time.Second)
	if err != nil || out != "answer\n" {
		t.Fatalf("call = %q, %v; want the answer and no error after %s", out, err, time.Since(t0))
	}
	pid := readPid(t, pidfile)
	for i := 0; i < 30 && alive(pid); i++ {
		time.Sleep(100 * time.Millisecond) // a killed process is reaped a moment later
	}
	if alive(pid) {
		t.Errorf("the helper (pid %d) outlived the CLI's exit: the group was not killed", pid)
	}
}

// TestHelperCall is not a test: TestCallKillsTheGroupOnInterrupt and
// TestCallLeavesTheGroupOnAnIgnoredSignal run this binary as a subprocess with
// DREAM_HELPER_DIR set.
func TestHelperCall(t *testing.T) {
	t.Parallel()

	dir := os.Getenv("DREAM_HELPER_DIR")
	if dir == "" {
		t.Skip("helper process")
	}
	if os.Getenv("DREAM_HELPER_RESET_SIGNALS") == "1" {
		signal.Reset(syscall.SIGHUP, syscall.SIGINT)
	}
	callWithin([]string{"/bin/sh", filepath.Join(dir, "holder")}, "", dir, append(os.Environ(), "PIDFILE="+filepath.Join(dir, "pid")), 5*time.Second, time.Second)
}

// Ctrl-C on a hand-run `fyr dream` reached the CLI while it shared
// fyr's process group; in its own group it ran on as an orphan with
// the operator's credentials (review of the BUG-169 fix, round 1). An
// interrupt or a termination kills the group, then fyr dies as before.
func TestCallKillsTheGroupOnInterrupt(t *testing.T) {
	t.Parallel()
	for name, sig := range map[string]os.Signal{"interrupt": os.Interrupt, "hangup": syscall.SIGHUP, "terminate": syscall.SIGTERM} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			callKilledBy(t, sig)
		})
	}
}

func callKilledBy(t *testing.T, sig os.Signal) {
	dir := t.TempDir()
	pidfile := filepath.Join(dir, "pid")
	if err := os.WriteFile(filepath.Join(dir, "holder"), []byte("#!/bin/sh\nsleep 60 &\necho $! > \"$PIDFILE\"\nsleep 60\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killPidFile(pidfile) })
	// Non-interactive shells often launch `go test` with SIGHUP/SIGINT set to
	// SIG_IGN. Catching both briefly across Start makes execve(2) reset them to
	// SIG_DFL in the child (matching os/signal's TestDetectNohup).
	unignore := make(chan os.Signal, 1)
	signal.Notify(unignore, syscall.SIGHUP, syscall.SIGINT)
	c := exec.Command(os.Args[0], "-test.run=^TestHelperCall$")
	c.Env = append(os.Environ(), "DREAM_HELPER_DIR="+dir, "DREAM_HELPER_RESET_SIGNALS=1")
	err := c.Start()
	signal.Stop(unignore)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	for i := 0; i < 50 && pid == 0; i++ {
		if b, err := os.ReadFile(pidfile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		time.Sleep(100 * time.Millisecond)
	}
	if pid == 0 {
		c.Process.Kill()
		t.Fatal("the holder never started")
	}
	if err := c.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	if waitErr := c.Wait(); waitErr == nil {
		t.Fatalf("helper exited cleanly instead of dying from %v", sig)
	} else if ws, ok := c.ProcessState.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != sig {
		t.Fatalf("helper wait status = %v (err %v), want signal %v", c.ProcessState, waitErr, sig)
	}
	for i := 0; i < 30 && alive(pid); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if alive(pid) {
		t.Errorf("the helper (pid %d) survived %v: the group was not killed", pid, sig)
	}
}

// `nohup fyr dream --all &` ignores the hangup, and a background job
// of a non-interactive shell the interrupt. Notify took the ignored signal
// over, killed the group on it, and the re-raise after Reset found it
// ignored again: the project in flight failed and fyr ran on (the gate
// security review of v2.6.2..66f3412, finding 1). An ignored signal now
// leaves the CLI alone.
func TestCallLeavesTheGroupOnAnIgnoredSignal(t *testing.T) {
	t.Parallel()
	for name, s := range map[string]struct {
		trap string
		sig  os.Signal
	}{"hangup": {"HUP", syscall.SIGHUP}, "interrupt": {"INT", os.Interrupt}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			callIgnoring(t, s.trap, s.sig)
		})
	}
}

func callIgnoring(t *testing.T, trap string, sig os.Signal) {
	dir := t.TempDir()
	pidfile := filepath.Join(dir, "pid")
	if err := os.WriteFile(filepath.Join(dir, "holder"), []byte("#!/bin/sh\nsleep 60 &\necho $! > \"$PIDFILE\"\nsleep 60\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The shell's trap sets the ignore and exec keeps it, as nohup does.
	c := exec.Command("sh", "-c", "trap '' "+trap+"; exec \"$0\" -test.run='^TestHelperCall$'", os.Args[0])
	c.Env = append(os.Environ(), "DREAM_HELPER_DIR="+dir)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { c.Wait(); close(exited) }()
	var pid int
	t.Cleanup(func() {
		c.Process.Kill()
		<-exited
		if pid != 0 {
			if pgid, err := syscall.Getpgid(pid); err == nil {
				syscall.Kill(-pgid, syscall.SIGKILL) // the holder's group outlives the helper's kill
			}
		}
	})
	for i := 0; i < 50 && pid == 0; i++ {
		if b, err := os.ReadFile(pidfile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		time.Sleep(100 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the holder never started")
	}
	if err := c.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20 && alive(pid); i++ {
		time.Sleep(100 * time.Millisecond) // a group killed by the signal is gone well inside this
	}
	if !alive(pid) {
		t.Errorf("the ignored %v killed the CLI's group (helper pid %d)", sig, pid)
	}
	select {
	case <-exited:
		t.Errorf("fyr exited on the ignored %v", sig)
	default:
	}
}

func readPid(t *testing.T, pidfile string) int {
	b, err := os.ReadFile(pidfile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func killPidFile(pidfile string) {
	if b, err := os.ReadFile(pidfile); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// A signal that reached the channel just before the CLI ended was dropped
// half the time: select picks at random between two ready cases, and on the
// end case `dream --all` went on to the next project (the release gate's
// review of v2.6.2..13c5bde). Run often enough that a coin flip cannot pass.
func TestRelayKeepsASignalQueuedAtTheEnd(t *testing.T) {
	t.Parallel()

	for i := 0; i < 200; i++ {
		sigs := make(chan os.Signal, 1)
		sigs <- syscall.SIGTERM
		waited := make(chan struct{})
		close(waited)
		got := false
		relay(sigs, waited, func(os.Signal) { got = true })
		if !got {
			t.Fatalf("run %d: a signal queued when the CLI ended was dropped", i)
		}
	}
	waited := make(chan struct{})
	close(waited)
	relay(make(chan os.Signal, 1), waited, func(os.Signal) { t.Error("no signal came, yet one was handled") })
}

type nonSyscallSignal string

func (s nonSyscallSignal) String() string { return string(s) }
func (s nonSyscallSignal) Signal()        {}

func TestCLICommandBoundsOutputAndSafeSignal(t *testing.T) {
	t.Parallel()

	cw := trail.NewCappedBuffer(8, nil)
	n, err := cw.Write([]byte("0123456789"))
	if err != nil || n != 10 || cw.String() != "01234567" || !cw.Truncated() {
		t.Fatalf("CappedWriter = (%d, %v, %q, truncated=%v)", n, err, cw.String(), cw.Truncated())
	}
	_, out, errb, err := cliCommand(context.Background(), []string{"agy"}, "hi", t.TempDir(), []string{})
	if err != nil {
		t.Fatalf("cliCommand: %v", err)
	}
	chunk := make([]byte, 1<<20)
	for range maxCLIStdout / len(chunk) {
		if _, err := out.Write(chunk); err != nil {
			t.Fatalf("out.Write: %v", err)
		}
	}
	if out.Truncated() || out.Len() != maxCLIStdout {
		t.Fatalf("out at limit: len=%d truncated=%v, want %d/false", out.Len(), out.Truncated(), maxCLIStdout)
	}
	if _, err := out.Write([]byte{'x'}); err != nil || !out.Truncated() || out.Len() != maxCLIStdout {
		t.Fatalf("out past limit: len=%d truncated=%v err=%v", out.Len(), out.Truncated(), err)
	}
	if _, err := errb.Write(chunk); err != nil || errb.Truncated() || errb.Len() != maxCLIStderr {
		t.Fatalf("errb at limit: len=%d truncated=%v err=%v", errb.Len(), errb.Truncated(), err)
	}
	if _, err := errb.Write([]byte{'x'}); err != nil || !errb.Truncated() || errb.Len() != maxCLIStderr {
		t.Fatalf("errb past limit: len=%d truncated=%v err=%v", errb.Len(), errb.Truncated(), err)
	}
	// Checked type assertion handles non-syscall.Signal without panicking.
	sigs := make(chan os.Signal, 1)
	sigs <- nonSyscallSignal("custom")
	waited := make(chan struct{})
	relay(sigs, waited, func(sig os.Signal) {
		if _, ok := sig.(syscall.Signal); ok {
			t.Error("unexpected syscall.Signal")
		}
	})
}
